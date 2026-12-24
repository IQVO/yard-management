---
id: agent
title: A2A agent
sidebar_label: A2A agent
sidebar_position: 3
description: "The yard-management Agent2Agent agent: the Agent Card, the yard_status skill at authority L1 and the request_yard_move skill at L3, the ranked exceptions and the in-band problems."
---

# A2A agent

`cmd/a2a` serves an [Agent2Agent](https://a2a-protocol.org) agent over JSON-RPC 2.0
([ADR 0020](/docs/adr/0020-a2a-inbound-adapter)). A2A is the delegation channel between agents: it answers from the
yard's own state through its own use cases, and facts still travel only as CloudEvents on Kafka (the write skill's event
leaves through the transactional outbox like any other).

| | |
| --- | --- |
| Listen address | `A2A_ADDR`, default `:8093` |
| JSON-RPC endpoint | `/` and `/a2a` (`SendMessage`; header `A2A-Version` as the SDK sends it) |
| Agent Card | `GET /.well-known/agent-card.json`, advertising `A2A_AGENT_URL` (required, absolute http(s) URL) |
| Probes | `GET /healthz` (liveness), `GET /readyz` (drain gate and Postgres ping) |
| Needs | `DATABASE_URL`, `A2A_AGENT_URL`; no Kafka, no auth |
| Deployed by | the chart behind `a2a.enabled` (default off), Service `<release>-a2a:8093`; `A2A_AGENT_URL` defaults to that Service's DNS name |
| Gateway | `/api/a2a/yard-management` on the Agent Router (Envoy Gateway, no Kong annotation), rewritten to `/` (`a2a.route.enabled`, default off); set `a2a.agentUrl` to the gateway URL for callers outside the cluster |

## Skills

A request is the first message part, as a data part (or a text part holding the same JSON):
`{"skill": "<id>", "arguments": {...}}`. Unknown argument names are refused, and so are the snake_case names and tool
names of the REST and MCP surfaces.

| Skill | Tags | Arguments | Answer `data` |
| --- | --- | --- | --- |
| `yard_status` | `yard`, `trailer`, `read`, `authority:L1` | exactly one of `trailerId`; `unitNumber` (with an optional `siteId`); `siteId` | `yardStatus`: `scope` (`trailer`, `unit` or `site`), `asOf`, `site` (counts, site scope only), `trailers`, `exceptions` |
| `request_yard_move` | `yard`, `move`, `write`, `authority:L3` | `idempotencyKey` (required), `trailerId`, `to` (`kind` SPOT or DOOR, `code`), optional `reason`, `priorityBand`, `dueBy`, `proposalId`, `approvedBy`, `agentId` | `move`: id, state, from, to, reason, priorityBand, dueBy; `replayed` on a replay |

`yard_status` composes the three reads behind the MCP tools `get_trailer`, `list_trailers` and `get_yard_board`. A trailer
shows its state, location, load state, door work, seal, hold, open move and `dwellMinutes`. The `exceptions` are ranked by
rule: trailers on hold first (SECURITY, SEAL_BROKEN, DAMAGED, NOT_FOUND, QUALITY, then the longest on site), then moves
past their `dueBy` (the longest overdue first), then claimed moves whose hostler lease expired. A trailer lookup knows
holds only (its open move is an id, not a due time).

`request_yard_move` is the MCP `request_move` use case behind the same idempotency guard: the destination is validated now
and reserved by the open move, and a hostler claims it from the floor client. It is L3: call it only for a move a human
approved, and pass `proposalId`, `approvedBy` and `agentId`, so the `YardMoveRequested` event carries
`initiated_by` `{via: "a2a", proposal_id, approved_by, agent_id}`. A retry with the same `idempotencyKey` and arguments
returns the first answer (`replayed: true`) and raises no second event.

Every answer is ONE agent message with a data part (the envelope `{"skill", "data" | "problem"}`) and a text part (a one-line
summary), bound to the caller's contextId. Rejections are answered in-band as RFC 7807-shaped problems with the REST slugs
and statuses (`trailer-not-found` and `site-not-found` 404; `trailer-has-open-move`, `destination-reserved`,
`trailer-on-hold`, `location-occupied`, `door-closed`, `placement-rule-violated`, `inspection-required` and
`idempotency-key-reused` 409; `unknown-location` and `validation` 422), plus `invalid-argument`, `idempotency-key-required`,
`idempotency-key-invalid`, `unknown-skill` and `malformed-skill-request` (400) and `internal-error` (500, the cause only in
the logs). Each skill run is an `a2a.skill <id>` span.

Source: `cmd/a2a/`, `internal/adapters/inbound/a2a/` (`server.go`, `skills.go`, `skill_status.go`, `skill_move.go`,
`exceptions.go`, `problems.go`, `idempotency.go`, `attribution.go`). Tests: `internal/adapters/inbound/a2a/*_test.go` (the
real JSON-RPC wire over the in-memory store), `cmd/a2a/main_test.go` (router, card, boot config),
`cmd/a2a/main_integration_test.go` (real Postgres: the event is in the outbox with `initiated_by`);
`TestA2AAdapterDependencyRule` and `TestA2ASkillsDeclareAuthority` guard the shape.
