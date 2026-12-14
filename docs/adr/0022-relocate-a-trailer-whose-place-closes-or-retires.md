# ADR 0022: a trailer at a door that closes or a slot that retires is relocated, or flagged

Status: Accepted. Date: 2026-12-13.

## Context

A dock-scheduling door closure (`DoorClosureScheduled`) and a facility-layout slot decommissioning
(`LocationSlotDecommissioned`) only fed the local copies (`DoorClosureView`, `LocationView`). Both guarded only what
arrives next: `placementFor` refuses a closed door and an inactive slot. A trailer already DOCKED at the door or
PARKED on the spot stayed there with nothing reacting: no move, no exception, so a supervisor learned about it from the
floor. This context does not consume dock-scheduling's door retirement (appointments are dock-scheduling's business);
a retired door reaches the yard as facility-layout's `LocationSlotDecommissioned` of the Dock slot.

## Decision

Policy **DisplacedTrailerRelocation** runs for the trailer at a place when the place stops being usable:

- **When.** `DecommissionSlot` (spot or door) and `ScheduleClosure` when the door copy says the door is closed now
  (both in the consumed event's unit of work); a closure whose start lies ahead is taken by **`SweepDoorClosures`**,
  which reads the doors under a closure effective at its instant (`Closures.EffectiveDoors`, pages of 100 by door
  code) and runs the policy per door, each door its own unit of work. It does the same for every decommissioned
  spot or door a trailer still stands at (`Locations.RetiredOccupied`, pages of 100 by code), so a trailer whose
  relocation was cancelled there is taken again. The same sweep then revisits every flagged
  trailer (`TrailerRepo.ListDisplaced`, pages of 100 by trailer id, partial index of migration 0008) whose door is
  still closed or whose spot or door is still retired, so a trailer flagged for want of a free spot, for door work
  in progress or for a securing is relocated once that clears. A lifted or ended closure changes nothing.
- **Relocate through the existing move model.** The trailer gets a hostler `YardMove` (`FROM_DOOR` from a door,
  `RELOCATE` from a spot, default band) to the first free spot chosen by the existing `firstFreeSpot` rules: the
  site's parking zones, the hazmat and reefer placement rules (ADR 0014), holds and reservations. The move raises the
  existing `YardMoveRequested`; no new move reason.
- **Otherwise flag.** When no move can be requested the Trailer raises the new integration event
  **`TrailerDisplacementUnresolved`** {trailer_id, site_id, visit_id, location_kind, location_code, reason
  `DOOR_CLOSED`|`SLOT_RETIRED`, door_work, detail, flagged_at, version}: door work IN_PROGRESS (a trailer mid-loading
  or mid-unloading is never moved; the closure owner decides), the trailer is still secured at the door (ADR 0013),
  or there is no free compatible spot (a held trailer is relocated like any other: a hold refuses a door, not a
  spot), or the domain refuses the relocation request itself. The trailer records
  `displaced_at` / `displaced_from` (migration 0008), so it is flagged once per stay at a place; the marker is
  cleared when the trailer starts moving or departs, so a later stay is judged afresh. The supervisor's path for a
  flag the sweep cannot clear is `POST /moves` to a place of their choice (runbook, Sweeps).
- **Idempotent.** A trailer with an open move is left alone (a second pass requests no second move); a flagged
  trailer still at the same place is not flagged again. A sweep run twice counts nothing the second time.
- **Locks.** Each door or slot holds at most one trailer, so the policy writes one trailer and at most one move per
  unit of work and takes only the per-location advisory lock of the candidate spot, as every placement does; it is not
  a batch writer over many rows, and a door whose rows changed during a pass (concurrent modification, a move opened
  meanwhile, the spot taken) is skipped and taken by the next pass.

`TrailerDisplacementUnresolved` is published on `warehouse.yard-management.events` and mirrored on the analytics
topic like every integration type; it has no consumer yet (`x-no-consumer-reason`; exception-management is the
candidate reader). Standard vocabulary (ADR 0018): not mapped. The integration count goes from thirteen to fourteen,
the published count from 23 to 24.

## Consequences

- The sweep follows the repo's sweep pattern (ADR 0008): `POST /door-closure-sweeps` (`sweepDoorClosures`, tag
  Sweeps, optional Idempotency-Key, answers the `Sweep` shape) ships in this change. The chart CronJob that calls it
  on a timer (`sweeps-cronjob.yaml`, a `sweeps.doorClosures` value) is a follow-up after the release; until then,
  closures effective when scheduled and slot retirements are handled at once, and a closure whose start lies ahead
  is acted on when something calls the route.
- A closure lifted and scheduled again at the same door while the same trailer still stands there raises no second
  flag; the first one is still the open fact.
- A relocation move is an ordinary hostler move: claimed, leased and completed like any other.
- A closure lifted after its relocation was requested does NOT cancel that move. The existing cancel command
  (`CancelMove`, `POST /moves/{moveId}/cancellations`) is not called automatically because a relocation move cannot
  be told apart from another FROM_DOOR move of the same trailer (a supervisor's request, ClearDoorAfterWork): the
  move carries no origin marker, and cancelling the wrong one would undo a legitimate door clear. The move goes to a
  free parking spot, so letting it run is harmless; the supervisor cancels it by hand when the trailer should stay.
- A relocation the domain refuses (a value, a transition or a place it rejects before anything is written), in the
  closure or slot-decommission consumer and in the sweep alike, flags the trailer with
  `TrailerDisplacementUnresolved` for that stay (reason `DOOR_CLOSED` or `SLOT_RETIRED` by place, the refusal in
  `detail`), so the revisit pass of the sweep takes it again and nobody is left untold. The consumed fact is never
  blocked by a refusal: the local copy is updated. A trailer row that cannot even be read is logged at INFO and is not
  a flag. A race on a row (an open move, a reserved or occupied place) redelivers the event: in Postgres it aborted
  the consumer's transaction, so the consumer returns it like a transient error, and the retry sees the winner and
  commits the copy (the sweep skips the race instead; its next pass retries). Infrastructure errors and transaction
  conflicts redeliver the event too. The supervisor's `POST /moves` stays
  the escape hatch for any flag the sweep cannot clear.
- The sweep continues past a place that fails (logged at INFO with the location code, reported in a joined error)
  and treats deadlocks and serialization failures (`ports.ErrTransactionConflict`, SQLSTATE 40P01/40001) as a skip.
