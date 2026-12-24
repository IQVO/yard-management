# ADR 0020: A2A inbound adapter

## Status

Accepted (2026-12-02). Adds a third inbound (driving) adapter over the use cases of ADR 0002 and ADR 0008, next to REST and the MCP server (ADR 0007), which are
unchanged; the domain and the application layer are unchanged. Code: `internal/adapters/inbound/a2a` and `cmd/a2a`. Implements plan item YM-A1 of the agentic
gap plan (2026-12-02). Shape reference: the A2A agents of `warehouse-planning` (ADR 0018, the write skill) and `asrs-control` (ADR 0005, the read-only agent);
the fleet rule is `.claude/rules/fleet/a2a.md`.

## Context

The MCP server (ADR 0007) gives an agent that is wired to this context a set of TOOLS. What it does not give is a way for another context's agent (the
warehouse ops agent, a dock-scheduling planner, a carrier-facing agent) to DELEGATE a goal to this context's own agent and take an answer back: that is the
Agent2Agent protocol (A2A). The yard is a queue of physical work (moves, holds, inspections); the two questions agents ask of it are "where is this trailer,
what is on site, what needs attention first" and "move this trailer there", and the second is only asked after a person approved it.

The fleet rule fixes the frame: A2A carries delegation only (facts stay on Kafka as CloudEvents); at most two goal-shaped skills per context; a write skill
only where the MCP surface already has that exact write; unauthenticated; port 8093; the card at `/.well-known/agent-card.json`; `A2A_AGENT_URL` mandatory and
absolute; `a2a-go/v2` pinned at v2.7.0.

## Decisions

- **A separate binary, the same use cases.** `cmd/a2a` is its own composition root (like `cmd/mcp`): it runs the embedded migrations, opens the pgx pool and
  wires the SAME `usecases.Yard` the REST and MCP adapters use. JSON-RPC 2.0 over HTTP at `/` and `/a2a` (`SendMessage`), the Agent Card at
  `/.well-known/agent-card.json`, `GET /healthz` (liveness) and `GET /readyz` (drain gate and a Postgres ping), on `A2A_ADDR` (default `:8093`). The adapter
  imports the application layer and the domain only, and nothing imports it (`TestA2AAdapterDependencyRule`, both directions). No in-memory adapter in
  `cmd/**` (`TestRuntimeBinaryHasNoInMemoryAdapters`). Message-only: each skill run is one request and one reply message, no Task lifecycle.
- **Two skills, each a goal, each with an authority level** (the `authority:Ln` tag on the card, checked by `TestA2ASkillsDeclareAuthority`):

  | Skill | Level | Use cases | MCP twin |
  |---|---|---|---|
  | `yard_status` | L1 | `GetTrailer`, `ListTrailers`, `GetYardBoard` | `get_trailer`, `list_trailers`, `get_yard_board` |
  | `request_yard_move` | L3 | `RequestMove` | `request_move` |

  `yard_status` takes exactly one of `trailerId`, `unitNumber` (with an optional `siteId`) or `siteId`, and answers where the trailer is, or the whole
  picture of a site (every trailer on it with its location, state, hold, open move and dwell minutes; spot and door occupancy; open moves) plus the ranked
  exceptions. It changes nothing. `request_yard_move` takes the `request_move` arguments under camelCase names (`trailerId`, `to`, `reason`, `priorityBand`,
  `dueBy`) plus `idempotencyKey` (required) and the optional `proposalId`, `approvedBy` and `agentId`. No other tool is promoted to a skill: `cancel_move`,
  holds, seals, securing, inspections and the yard check stay MCP-only, and the actions of the gate clerk, the hostler and the dock operator are not offered
  on any agent surface.
- **The ranking is code.** The exceptions of `yard_status` are derived and ordered by rule, never by the model: a trailer on hold first (the reason by what
  it puts at risk: SECURITY, SEAL_BROKEN, DAMAGED, NOT_FOUND, QUALITY; then the longest on site), then a move past its `dueBy` (the longest overdue first),
  then a claimed move whose hostler lease expired; ties by trailer id. It needs no policy and no threshold, only facts the read use cases already carry
  (a hold, a `dueBy`, a lease instant), so it reads the three read use cases and nothing else. A reason the table does not know is still listed, last of
  the holds. The ranking of waiting trailers by free time (`recommend_next_door`, plan YF-35) is a later L2 and is not here.
- **The write is the MCP write.** `request_yard_move` runs `Yard.RequestMove` behind the idempotency guard (the same `ports.IdempotencyStore`, unit of work
  and lock the REST `Idempotency-Key` and the MCP `idempotencyKey` use, with the same replay classes of ADR 0019: a FINAL refusal is stored and replayed, a
  RETRYABLE one never; the same key with other arguments is `idempotency-key-reused`) and the same attribution (ADR 0007): the adapter stamps `initiated_by`
  `{via, proposal_id, approved_by, agent_id}` into the data of every event the call raises, in the unit of work of the move, with `via` set by the adapter
  to **`a2a`** (the fleet rule `agent-authority` names `mcp` or `a2a`; the caller never sets it). REST writes carry no `initiated_by`. The two agent adapters
  never import each other, so `AttributingPublisher` and the guard exist once in each package (the MCP twins are `internal/adapters/inbound/mcp/attribution.go`
  and `idempotency.go`); a fingerprint prefix keeps a key used on one surface from replaying an answer stored by the other. The write is L3: the caller applies
  the human approval (this endpoint is unauthenticated and cannot verify one), and `proposalId` and `approvedBy` say whose.
- **Problems are answers, with the REST vocabulary.** A request that is malformed, an unknown skill, a missing argument and every domain refusal are answered
  in-band as one RFC 7807-shaped `problem` in the reply (`type` under the REST namespace `https://errors.yard-management.warehouse-systems.dev/`, the same slug and
  status as the REST adapter: 404 `trailer-not-found`, 409 `trailer-has-open-move`, `destination-reserved`, `trailer-on-hold`, 422 `unknown-location`,
  `validation`, ...). `internal-error` is a 500 whose detail is adapter-owned: infrastructure text never reaches an agent, and the cause is logged on one line.
  `internal/adapters/inbound/a2a/replay_class_internal_test.go` reads the REST catalogue's source and holds the slug, status and replay class of every
  entry to it.
- **Strict, camelCase only.** The first message part is `{"skill", "arguments"}` as a data part (or a text part holding the same JSON); unknown fields and
  trailing data are refused (`malformed-skill-request`, `invalid-argument`). The snake_case and tool names of other surfaces are not accepted, and no answer or
  card text teaches them (`TestCardOffersOnlyTheCamelCaseVocabulary`).
- **No Kafka in this binary.** The write enqueues `YardMoveRequested` in the transactional outbox, in the same unit of work as the move; `cmd/relay` drains it.
  `cmd/a2a` starts no relay and no consumer and has no `KAFKA_BROKERS` (unlike `cmd/mcp`, whose `/readyz` also asks a broker): its readiness is Postgres only.
  A2A never replaces an event: the fact still leaves as a CloudEvent.
- **Unauthenticated**, like REST and MCP (fleet-wide revert 2026-09-11): the card declares no security scheme and there is no auth middleware
  (`TestNoAuthMiddlewareReintroduced`). Access control is the in-cluster boundary.
- **Chart.** An `a2a` block, default **off**: Deployment, Service `<release>-a2a:8093` and HTTPRoute (`/api/a2a/yard-management` rewritten to `/`), command
  `/app/a2a`. `A2A_AGENT_URL` defaults to the Service DNS name (override with `a2a.agentUrl` for callers outside the cluster). The route carries no `konghq.com`
  annotation and its `parentRefs` come from `a2a.route.parentRefs`, which warehouse-infra's `helm-values/_platform.yaml` anchor points at the `agent-router`
  Gateway (Envoy Gateway): there is no fallback to `gatewayApi.parentRefs`, which is Kong (warehouse-infra ADR 0014). `charts/yard-management/tests` pin all of it.
- **Telemetry.** Same standard as the siblings (ADR 0017): `OTEL_SERVICE_NAME` `yard-management-a2a`, the fleet middleware order, `http.server.request.duration`,
  one server span per request and an `a2a.skill <id>` span per skill run.

## Consequences

- Other contexts' agents can ask the yard for its status and request a move over A2A without being wired to this context's MCP server; the answer is the one
  REST and MCP would give, in the REST problem vocabulary.
- One more binary and one more chart component, both **off** by default; warehouse-infra turns them on (`a2a.enabled`, `a2a.route.enabled`) when the cluster
  has the pod, and the agent registry (`iqvo-assets-control`, plan decision 5a) learns the two skills from the card.
- The guard and the attribution decorator are duplicated between the MCP and A2A packages. That is the price of two sibling adapters that never import each
  other; a change to the replay classes or to the `initiated_by` shape changes both (the parity tests of each package catch a drift from REST).
- `initiated_by.via` is now `mcp` or `a2a`: a consumer of the event that reads `via` must accept both (the field is optional and unchanged for MCP).
- A card change (skills, arguments) also updates the fleet card index of the warehouse-docs site (its live-card drift check fails otherwise).

## Alternatives considered

- **A skill per MCP tool.** Rejected by the fleet rule (at most two goal-shaped skills): the agent that wants `cancel_move` or `place_hold` uses MCP.
- **`via: mcp` on A2A writes.** It would make the surface of an event unreadable; the rule names both values and the adapter, not the caller, sets it.
- **Sharing the guard through a package both adapters import.** The adapters may depend on the application and the domain only; a shared package under
  `internal/adapters` would be a third inbound dependency, and one under `internal/application` would put an adapter concern in the use-case layer.
- **A read skill that takes the policy's dwell thresholds into the ranking.** It would add a fourth read (`get_yard_policy`) to a skill defined over three,
  and a threshold the owner has not set is a guess; the ranking uses facts only.
