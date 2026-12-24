---
id: agent-features
title: Agent features
sidebar_label: Agent features
sidebar_position: 3
description: "Four MCP tools of yard-management over its existing read models: recommend_next_door, propose_pickup_plan, list_gate_record_gaps (L2) and check_time_on_site (L1): rules, inputs, answers and what they never do."
---

# Agent features

[ADR 0021](/docs/adr/0021-agent-features-next-door-pickup-plan-gaps-time-on-site) adds four tools to the MCP server
([MCP tools](/docs/mcp/tools)). They answer four questions of the people who run the yard with a decision made by code, not by the
model, and **none of them writes**: no event, no state change, no Kafka message, no call to another context. Every figure is a count of
**minutes** or an instant; no answer carries an amount of money.

| Tool | Level | Question |
| --- | --- | --- |
| `recommend_next_door` | L2 | which waiting trailer should get the next free door |
| `propose_pickup_plan` | L2 | what must be done, and by when, to have this trailer ready for its pickup |
| `list_gate_record_gaps` | L2 | where does the gate record not add up |
| `check_time_on_site` | L1 | how long was this visit on site, and does a carrier's claim agree |

An L2 tool recommends: it is annotated `readOnlyHint: true`, takes no `idempotencyKey` or attribution argument, and a person decides.
A plan is carried out through the L3 tools that already exist, each with its own approval.

## `recommend_next_door`

Input: `siteId` (required). Answers `siteId`, `asOf`, `policy` (`declared`, `freeTimeMinutes`), `freeDoors`, `ranked` and `excluded`.
Fails with `site-not-found` for a site with no known location.

Candidates are the trailers on site that are `PARKED` or `IN_MOVE`. A trailer **on hold**, or with an **open move**, is not ranked; it is
in `excluded` with `reasonCode` `ON_HOLD` (the hold reason in `detail`) or `OPEN_MOVE`. The rest are ranked by, in order:

1. minutes left on the clock, least first;
2. dwell minutes, longest first;
3. placement constraint: hazmat, then reefer (a declared need for a plug), then none;
4. trailer id.

The clock is the yard policy's detention **free time** (`freeTimeMinutes`). A site that declared none falls back to the **dwell threshold of
the trailer's kind**; a site with neither has no clock and the trailer ranks after every timed one.

| `reasonCode` | `basis` | Meaning |
| --- | --- | --- |
| `FREE_TIME_EXHAUSTED` | `FREE_TIME` | zero or less free time left |
| `FREE_TIME_RUNNING` | `FREE_TIME` | free time left |
| `DWELL_THRESHOLD_REACHED` | `DWELL_THRESHOLD` | no free time declared; the kind's threshold is reached |
| `DWELL_THRESHOLD_RUNNING` | `DWELL_THRESHOLD` | no free time declared; threshold not reached |
| `NO_CLOCK` | `NONE` | the policy has neither; `remainingMinutes` is null |

A row also shows `dwellMinutes`, `remainingMinutes`, `constraint` (`HAZMAT`, `REEFER` or null), `eligibleFreeDoors` (the free doors the
placement rules let the trailer take now), `preDockInspectionPending` and a `detail` sentence. `freeDoors` are the doors that are open,
empty and not the destination of a move; an empty list means the ranking is for the next door that frees. Act on it with `request_move`.

## `propose_pickup_plan`

Input: exactly one of `appointmentId` and `trailerId`, and `pickupAt` (RFC 3339, after now). Both or neither, or a `pickupAt` that
is not after now, is `validation`; an unknown `trailerId` is `trailer-not-found`.

The trailer is the one named, or the one on site that came for the appointment. The plan lists, in this order, the steps still to do:

| Step | When | Tool that carries it out | Minutes |
| --- | --- | --- | --- |
| `INSPECTION` (one per pending rule) | the policy requires a PRE_DOCK or PRE_DEPARTURE inspection the trailer has not passed; PRE_DOCK is skipped for a docked trailer | `open_inspection` | 15 (planning allowance) |
| `SEAL_CHECK` | the trailer is loaded | `record_seal` | 5 (planning allowance) |
| `MOVE_TO_DOOR` | the trailer is not docked | `request_move` | the policy's hostler lease, rounded up to whole minutes |

The steps are **timed backward**: the last finishes at `pickupAt`, each earlier one when the next starts. Every step has `startBy`, `finishBy`,
`minutes`, `durationSource` (`POLICY_LEASE` or `PLANNING_ALLOWANCE`; no inspection or seal check duration exists in the model, so the two
allowances are fixed constants), `tool`, `authority` (`L3`) and `arguments` for the tool. The caller adds `idempotencyKey` and the attribution
arguments when a person approves the step. The door is the appointment's own when the trailer may take it, else the first free door by code.

`escalate` is true when a person must decide, with `escalationReasons` from: `UNKNOWN_APPOINTMENT`, `NO_TRAILER_FOR_APPOINTMENT`,
`TRAILER_NOT_ON_SITE`, `TRAILER_ON_HOLD`, `TRAILER_HAS_OPEN_MOVE`, `NO_DOOR_AVAILABLE`, `INSUFFICIENT_TIME`. For `INSUFFICIENT_TIME` the steps are still
listed and `shortfallMinutes` says how late the first would have to start; otherwise `slackMinutes` says how long the person can wait.
Nothing is reserved: the door is taken only by the `request_move` a person calls.

## `list_gate_record_gaps`

Input: `siteId` (required). Fails with `site-not-found` for a site with no known location. Answers `missingCheckOuts`, `unseenTrailers`,
`unjudgedVisitIds`, `checkedYardChecks` and `truncated`.

- **`missingCheckOuts`** (`CHECKOUT_MISSING_PAST_POLICY_TIME`): a visit still `CHECKED_IN` for more minutes than the policy time: the free time, or
  the longest dwell threshold of the kinds the visit brought when there is no free time (`limitSource` says which). Evidence: `visitId`, `arrivedAt`,
  `minutesOnSite`, `limitMinutes`, `overMinutes`, `trailerIds`. The most over first.
- **`unseenTrailers`** (`SEEN_BY_YARD_CHECK_ABSENT_FROM_BOARD`): a unit a closed yard check recorded as `UNEXPECTED` that is still not on the
  board. Evidence: `unitNumber`, `yardCheckId`, `locationCode`, `seenAt` (the closing time of the check). The latest five closed checks are read.
- **`unjudgedVisitIds`**: open visits the policy has no number to judge. They are not "clean".

This is a finding for a person, not proof: a visit may be legitimately detained past the free time. Nothing is corrected.

## `check_time_on_site`

Input: `visitId` (required) and `claimedMinutes` (optional, 0 to 527040). Answers `status` (`ON_SITE`, `CHECKED_OUT`, `REJECTED`), `gateIn`,
`gateOut` (null while on site), `asOf`, `recordedMinutes` (whole minutes; to `asOf` while on site; 0 for a rejected visit) and `events`
(`VisitCheckedIn`, `VisitCheckedOut` or `VisitRejected`, each with its timestamp). With a claim it also returns `claimedMinutes`,
`differenceMinutes` (**claimed minus recorded**) and `verdict` (`MATCHES_RECORD`, `EXCEEDS_RECORD`, `BELOW_RECORD`). It never returns an
amount. Fails with `visit-not-found` or, for a negative or oversized claim, `validation`.

## The A2A agent

The A2A agent ([A2A agent](/docs/a2a/agent)) is unchanged by ADR 0021: these four are MCP-only.
