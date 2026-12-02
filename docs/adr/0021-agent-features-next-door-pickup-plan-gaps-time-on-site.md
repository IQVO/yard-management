# ADR 0021: Agent features: next-door recommendation, pickup preparation plan, gate-record gaps and time-on-site check

## Status

Accepted (2026-12-02). Refines 0007 (the MCP tool budget goes from twenty-one to twenty-five and a second authority level, L2, is used) and 0020 (the A2A agent is
unchanged, see "The A2A agent is left alone"). Additive: no topic, no event type, no table, no existing request and no existing field changes, and no tool writes.
Implements plan items YF-35, YF-36, YF-37 and YF-38 of the agentic gap plan (wave 2, 2026-12-02). Code: `internal/domain/yardplan`,
`internal/application/usecases/agent_features.go`, `internal/application/views/agent.go`, `internal/adapters/inbound/mcp/tools_agent.go`.

## Context

The yard is a queue of physical work, and the people who run it ask four questions the existing tools answer only with raw facts the agent has to assemble
itself: *which waiting trailer should get the next free door*, *what must be done, and by when, to have this trailer ready for its pickup*, *where does the gate
record not add up*, and *how long was this visit really on site*. Vendors ship these as named single-job agents that recommend and leave the decision to a person
(Loadsmart's yard task orchestration and detention agents are the closest; the second is explicit that a missed check-out scan is a case for a person). Our own
rules fix the frame: deterministic code decides, the model only words the answer; a recommendation changes no state; nothing here involves money (yard
contexts speak minutes, never amounts); no live call to a sibling context (ADR 0003, CLAUDE.md rule 4); no new Kafka type.

## Decisions

- **Four MCP tools over the existing read models, no write.** They are tools of the existing `cmd/mcp` server, over the same `usecases.Yard`, and need no new
  binary, port, topic or chart value.

  | Tool | Level | Plan item | Use case | Answers |
  |---|---|---|---|---|
  | `recommend_next_door` | L2 | YF-35 | `RecommendNextDoor` | the waiting trailers ranked for the next free door, a reason code per row |
  | `propose_pickup_plan` | L2 | YF-36 | `ProposePickupPlan` | the steps that prepare a pickup, timed backward from it, with an `escalate` flag |
  | `list_gate_record_gaps` | L2 | YF-37 | `ListGateRecordGaps` | visits with a missing check-out and units a yard check saw that the board lacks, with evidence |
  | `check_time_on_site` | L1 | YF-38 | `CheckTimeOnSite` | a visit's recorded gate-in, gate-out or still-on-site, the minutes, and the difference from a claimed figure |

  An L2 tool is annotated read-only, idempotent and closed-world like an L1 tool, takes no `idempotencyKey` and no attribution argument (it raises no event, so
  there is nothing to attribute), and declares `com.warehouse/authority: L2` in its `_meta`. `TestToolSurface` pins the exact set (the budget `maxTools` is raised
  from twenty-one to twenty-five here, a reviewed act), `TestToolRegistryGolden` pins every description, schema and annotation, and the fleet fitness tests
  (`TestEveryMCPToolDeclaresAuthority`, `TestMCPWriteToolsAreAtLeastL3`) accept the new level. A person who accepts a plan carries it out through the L3 tools of
  ADR 0007 and ADR 0015 (`request_move`, `record_seal`, `open_inspection`) with an approval and an `idempotencyKey`, exactly as before; this ADR adds no write.

- **The ranking is a pure function.** `internal/domain/yardplan` holds the four decisions as functions of facts and an instant: no I/O, no clock read, no
  randomness. The same facts give the same answer in the same order whatever order the use case listed them in (property tests), and the package is covered by
  the repo's mutation gate (`mutation-fast` runs gremlins once per `internal/domain/*` package, so the new package is picked up with no list to edit).

- **`recommend_next_door` (YF-35).** The candidates are the trailers on site that are PARKED or IN_MOVE (a DOCKED trailer already has its door). A trailer
  on hold, or with an open move, is not ranked: it is listed in `excluded` with the reason (`ON_HOLD` with the hold reason, `OPEN_MOVE`). The rest are ordered by

  1. the **remaining minutes** on the clock, ascending (the least left first; a trailer with no clock after every timed one),
  2. **dwell minutes**, descending,
  3. **placement constraint**: a hazardous load (hazard class declared), then a load that needs a plug (`requiresTemperatureControl`, the declaration of
     ADR 0014, not the REEFER kind), then none,
  4. **trailer id**, ascending.

  **The clock is the free time the policy already has.** `YardPolicy.freeTimeMinutes` (the detention clock, ADR 0002, optional, 0 = none) is a number of minutes:
  remaining = `freeTimeMinutes - dwellMinutes`. A site that declared no free time falls back to the **dwell threshold of the trailer's kind**
  (`dwellThresholdMinutes`, the alert of `SweepDwell`): remaining = `threshold - dwell`, and the row says so (`basis: DWELL_THRESHOLD`, reason codes
  `DWELL_THRESHOLD_*`). A site with neither has no clock: the row has `remainingMinutes: null`, `basis: NONE`, `reasonCode: NO_CLOCK`, and ranks after every timed
  trailer by dwell. The reason codes are `FREE_TIME_EXHAUSTED` (zero or less left), `FREE_TIME_RUNNING`, `DWELL_THRESHOLD_REACHED`, `DWELL_THRESHOLD_RUNNING` and
  `NO_CLOCK`. Dwell counts whole minutes from arrival, the way `Trailer.DwellMinutes` and `VisitCheckedOut.onSiteMinutes` do. Each row also lists the **free
  doors the trailer may take now** (the door is open, empty and not reserved by a move, and the real placement rules `Trailer.CanPlaceAt` accept it: dock flow,
  closure, hold) and whether a PRE_DOCK inspection of the policy is still pending, so the dock lead sees at once that the top trailer cannot take the door that
  just freed. The ranking itself does not depend on the doors.

- **`propose_pickup_plan` (YF-36).** The input is exactly one of `appointmentId` and `trailerId`, and `pickupAt` (RFC 3339, after now). The trailer is the one named,
  or the not-departed trailer that came for the appointment (`TrailerRepo.FindByAppointment`). The steps still to do are, in this fixed order:
  the **inspections** the policy requires at the PRE_DOCK and PRE_DEPARTURE gates that the trailer has not passed (judged by `inspection.Judge` over its completed
  inspections; PRE_LOAD is not planned, the plan does not sequence loading), the **seal check** of a loaded trailer, and the **move to a door** (none when the
  trailer is already DOCKED). The door is the appointment's own when the trailer may take it, else the first door of the site, by code, that is free and that
  `CanPlaceAt` accepts, judged at the pickup time. The steps are placed **backward from the pickup**: the last finishes at `pickupAt`, each earlier one finishes
  when the next starts; each carries `startBy`, `finishBy`, `minutes`, the L3 `tool` that carries it out and its `arguments`.

  **Durations.** The only duration in the yard policy is the hostler lease: it is how long a hostler has to complete a move, so the move step takes
  `ceil(leaseSeconds / 60)` minutes (`durationSource: POLICY_LEASE`; default 300 s = 5 min). Neither an inspection nor a seal check has a duration anywhere in the model
  (templates carry items, not minutes). Rather than invent a per-template figure, the plan uses two **fixed planning allowances**, named constants of the
  `yardplan` package: 15 minutes per required inspection and 5 for the seal check (`durationSource: PLANNING_ALLOWANCE`). They are a stated assumption of this ADR, shown
  on every step, and a site-tunable duration is a policy change for a later ADR.

  **Escalation.** `escalate` is true, with `escalationReasons`, when a person must decide: `UNKNOWN_APPOINTMENT` (not in the local copy), `NO_TRAILER_FOR_APPOINTMENT`,
  `TRAILER_NOT_ON_SITE` (departed), `TRAILER_ON_HOLD`, `TRAILER_HAS_OPEN_MOVE`, `NO_DOOR_AVAILABLE`, and `INSUFFICIENT_TIME` (the first step would have to start before now;
  `shortfallMinutes` says by how much, rounded up, and the steps are still listed so the person sees what does not fit). An explicit `trailerId` the yard has never
  seen is the usual `trailer-not-found`. A `pickupAt` that is not after now, or both or neither reference, is `validation`. The plan never reserves a door or a trailer:
  between the proposal and the person's `request_move` another move may take the door, and that call is refused with `destination-reserved` as always.

- **`list_gate_record_gaps` (YF-37).** Two findings, each with its evidence, nothing corrected:
  - **`CHECKOUT_MISSING_PAST_POLICY_TIME`**: a visit still CHECKED_IN whose minutes on site are strictly more than the policy time. The policy time is the
    **detention free time** when the site declares one, otherwise the **longest dwell threshold among the kinds of the trailers the visit brought** (a kind with no
    threshold is ignored), and the finding says which (`limitSource`). Evidence: visit id, recorded arrival, minutes on site, the limit, the minutes over, the
    trailer ids. The rule flags what the record shows (a visit open past the time the policy allows a truck on site); it cannot see the tractor, so it proposes
    nothing about the cause. A visit the policy has no number for is not silently clean: it is named in `unjudgedVisitIds`.
  - **`SEEN_BY_YARD_CHECK_ABSENT_FROM_BOARD`**: a unit a closed yard check recorded as UNEXPECTED (the model did not know it on site when the check closed) that is
    **still** not on the board (no not-departed trailer of the site has that unit number). Evidence: unit number, yard check id, location, the check's closing time (a
    check records no per-sighting time). The latest **five** closed checks of the site are read; one row per unit, its latest sighting.

  The read needs one new method on an existing port: `CheckRepo.ListClosedBySite(siteId, limit)`, a query over the existing `yard_checks` table (closed checks,
  newest first). No migration, no new table; the memory adapter and the Postgres adapter implement it and the shared repository contract pins both.

- **`check_time_on_site` (YF-38).** Input `visitId` and an optional `claimedMinutes` (0 to 527040, a year of minutes). The answer: `status` (`ON_SITE`: gate-in
  recorded, no gate-out yet, minutes run to `asOf`; `CHECKED_OUT`; `REJECTED`: the gate turned the visit away, 0 minutes), `gateIn`, `gateOut`, `recordedMinutes`, and
  the `events` with their timestamps (`VisitCheckedIn`, `VisitCheckedOut` or `VisitRejected`). With a claim it adds `differenceMinutes` (**claimed minus recorded**:
  positive when the claim is longer than the record) and a `verdict` (`MATCHES_RECORD`, `EXCEEDS_RECORD`, `BELOW_RECORD`). It never returns an amount: no rate, no fee,
  no currency exists in this context. It is the inbound-claim side of the dispute packet of plan item YF-7: the packet that will assemble evidence for a charge
  reads this figure, and the decision on a dispute stays with a person.

- **The A2A agent is left alone.** ADR 0020 keeps its two skills. The brief allowed extending `yard_status` only if its output could embed the ranked
  exceptions it already computes. It cannot, without changing its contract: its `exceptions` are holds, overdue moves and expired leases, derived from the board
  and the open moves with no policy; the new answers need the site policy, the inspection record and (for gaps) visits and yard checks, three reads the skill is
  defined without, and a field added to the skill's answer changes the Agent Card's declared output and the fleet card index. `recommend_next_door` and the other
  three stay MCP-only; promoting any of them to a skill is a later decision under the fleet rule of at most two goal-shaped skills.

- **Minutes, never money; no PII.** Every figure is a count of minutes or an instant. The answers carry trailer ids, unit numbers, visit ids and door codes already
  exposed by `get_trailer`, `get_visit` and `get_yard_board`; no driver reference, tractor plate or carrier name is added to any new answer.

- **No new event, no sibling call, no new Kafka.** The tools read the yard's own aggregates and the local copies of ADR 0003 (the appointment copy, the location
  copy, the door closures); they publish nothing (`TestRecommendNextDoor`, `TestProposePickupPlan` and `TestListGateRecordGaps` assert the outbox is unchanged).

## Consequences

- An agent, or a dock lead's assistant, can ask the yard for a ranked next door, a timed pickup plan, the gaps in the gate record and a carrier's claim checked
  against the record, and gets the same answer for the same yard every time. Deciding stays with a person: nothing here moves a trailer, places a hold or
  corrects a visit.
- The tool surface grows from twenty-one to twenty-five and the MCP server uses L2 for the first time; docs, the golden registry and the fleet catalogue (regenerated
  by the controller from the next release's `system/<version>/` bundle) carry the new tools.
- The pickup plan rests on two planning allowances that are not in the policy. A site whose inspections take longer sees `INSUFFICIENT_TIME` later than reality;
  a per-template or per-site duration is the follow-up that removes the assumption.
- The missing-check-out finding is a policy-time rule, not proof: a visit may legitimately be detained past the free time. The finding is evidence for a person,
  worded as such, and `unjudgedVisitIds` makes the sites without a free time or threshold visible instead of clean.
- `ports.CheckRepo` gains one method; any test double of it must implement `ListClosedBySite`.

## Alternatives considered

- **Rank by `get_yard_dwell_report`.** It reads the analytics store, which `cmd/mcp` does not wire, and it is an aggregate by kind, not per trailer.
- **A per-template inspection duration.** It needs a template field, a migration and an owner for the numbers; the allowance is explicit and replaceable.
- **Reserve the door when proposing the plan.** It would make a read a write and strand a door when the person never approves; the existing reservation at
  `request_move` is the right moment.
- **Compute the gap of a missing check-out from the tractor's plate leaving.** The yard records no tractor movement other than the gate scan that is missing.
- **Add the rankings to `yard_status`.** See "The A2A agent is left alone".
