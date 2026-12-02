package yardplan

import (
	"cmp"
	"slices"
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// ReasonCode says in one word why a waiting trailer ranks where it does: where
// it stands against the clock of the site policy.
type ReasonCode string

// The reason codes of a ranked row.
const (
	// ReasonFreeTimeExhausted: the detention free time is used up (zero or less left).
	ReasonFreeTimeExhausted ReasonCode = "FREE_TIME_EXHAUSTED"
	// ReasonFreeTimeRunning: the detention free time still has minutes left.
	ReasonFreeTimeRunning ReasonCode = "FREE_TIME_RUNNING"
	// ReasonDwellThresholdReached: the site declares no free time, and the dwell
	// threshold of the trailer's kind is reached.
	ReasonDwellThresholdReached ReasonCode = "DWELL_THRESHOLD_REACHED"
	// ReasonDwellThresholdRunning: no free time declared; the kind's dwell
	// threshold is not reached yet.
	ReasonDwellThresholdRunning ReasonCode = "DWELL_THRESHOLD_RUNNING"
	// ReasonNoClock: the policy has neither free time nor a threshold for the kind,
	// so only the dwell is known and the trailer ranks after every timed one.
	ReasonNoClock ReasonCode = "NO_CLOCK"
)

// Constraint is the placement constraint a trailer carries (ADR 0014) that the
// ranking uses as a tie-break: a hazardous load, or a load that needs a plug.
type Constraint string

// The constraints.
const (
	ConstraintNone   Constraint = ""
	ConstraintHazmat Constraint = "HAZMAT"
	ConstraintReefer Constraint = "REEFER"
)

// weight orders the constraints for the tie-break: the more placement-bound a
// trailer is, the earlier it is offered the door.
func (c Constraint) weight() int {
	switch c {
	case ConstraintHazmat:
		return 2
	case ConstraintReefer:
		return 1
	}
	return 0
}

// ExclusionCode says why a trailer is not offered the door.
type ExclusionCode string

// The exclusion codes.
const (
	// ExcludedOnHold: the trailer is on hold (damaged, seal broken, ...); a held
	// trailer is not docked or moved to a door. Detail carries the hold reason.
	ExcludedOnHold ExclusionCode = "ON_HOLD"
	// ExcludedOpenMove: the trailer already has an open move; the move decides where it goes.
	ExcludedOpenMove ExclusionCode = "OPEN_MOVE"
)

// Waiting is one trailer that may be offered the next free door: the facts of its
// board entry the ranking reads.
type Waiting struct {
	TrailerID  string
	UnitNumber string
	Kind       shared.TrailerKind
	ArrivedAt  time.Time
	// Hold is the hold reason, "" when not held.
	Hold string
	// OpenMove is true when a REQUESTED or CLAIMED move exists for the trailer.
	OpenMove bool
	// HazmatClass and NeedsTemperatureControl are the placement constraints the
	// trailer declares (ADR 0014).
	HazmatClass             shared.HazmatClass
	NeedsTemperatureControl bool
}

func (w Waiting) constraint() Constraint {
	if w.HazmatClass != "" {
		return ConstraintHazmat
	}
	if w.NeedsTemperatureControl {
		return ConstraintReefer
	}
	return ConstraintNone
}

// Row is one ranked trailer.
type Row struct {
	Rank       int
	TrailerID  string
	UnitNumber string
	Kind       shared.TrailerKind
	ArrivedAt  time.Time
	// DwellMinutes is the time on site so far.
	DwellMinutes int64
	// RemainingMinutes is the minutes left on the clock (negative once past it);
	// nil when the policy has no clock for the trailer (Basis NONE).
	RemainingMinutes *int64
	Basis            Basis
	Reason           ReasonCode
	Constraint       Constraint
}

// Excluded is a trailer left out of the ranking, with the reason.
type Excluded struct {
	TrailerID  string
	UnitNumber string
	Reason     ExclusionCode
	Detail     string
}

// NextDoor is the answer of RankNextDoor.
type NextDoor struct {
	Rows     []Row
	Excluded []Excluded
}

// RankNextDoor ranks the waiting trailers for the next free door (YF-35). Held
// trailers, and trailers with an open move, are excluded with a reason. The rest
// are ordered by
//
//  1. remaining minutes on the clock, ascending (the least left first; a trailer
//     with no clock after every timed one),
//  2. dwell minutes, descending,
//  3. placement constraint: hazmat, then reefer, then none,
//  4. trailer id, ascending,
//
// so the same facts give the same ranking whatever order they are listed in. The
// clock is the policy's detention free time, or the dwell threshold of the kind
// when the site declares no free time (Clock.Remaining).
func RankNextDoor(waiting []Waiting, clock Clock, now time.Time) NextDoor {
	out := NextDoor{Rows: []Row{}, Excluded: []Excluded{}}
	for _, w := range waiting {
		if e, skip := exclusion(w); skip {
			out.Excluded = append(out.Excluded, e)
			continue
		}
		out.Rows = append(out.Rows, rowOf(w, clock, now))
	}
	slices.SortFunc(out.Rows, compareRows)
	for i := range out.Rows {
		out.Rows[i].Rank = i + 1
	}
	slices.SortFunc(out.Excluded, func(a, b Excluded) int { return cmp.Compare(a.TrailerID, b.TrailerID) })
	return out
}

// exclusion says whether w is left out, and why. A hold is reported before an
// open move: a held trailer cannot be moved to a door either way.
func exclusion(w Waiting) (Excluded, bool) {
	if w.Hold != "" {
		return Excluded{TrailerID: w.TrailerID, UnitNumber: w.UnitNumber, Reason: ExcludedOnHold, Detail: w.Hold}, true
	}
	if w.OpenMove {
		return Excluded{TrailerID: w.TrailerID, UnitNumber: w.UnitNumber, Reason: ExcludedOpenMove}, true
	}
	return Excluded{}, false
}

func rowOf(w Waiting, clock Clock, now time.Time) Row {
	dwell := DwellMinutes(w.ArrivedAt, now)
	remaining, basis := clock.Remaining(w.Kind, dwell)
	r := Row{
		TrailerID: w.TrailerID, UnitNumber: w.UnitNumber, Kind: w.Kind, ArrivedAt: w.ArrivedAt.UTC(),
		DwellMinutes: dwell, Basis: basis, Reason: reasonOf(basis, remaining), Constraint: w.constraint(),
	}
	if basis != BasisNone {
		r.RemainingMinutes = &remaining
	}
	return r
}

func reasonOf(basis Basis, remaining int64) ReasonCode {
	switch basis {
	case BasisFreeTime:
		if remaining <= 0 {
			return ReasonFreeTimeExhausted
		}
		return ReasonFreeTimeRunning
	case BasisDwellThreshold:
		if remaining <= 0 {
			return ReasonDwellThresholdReached
		}
		return ReasonDwellThresholdRunning
	}
	return ReasonNoClock
}

// compareRows is the documented order. A row with no remaining figure sorts after
// every row with one.
func compareRows(a, b Row) int {
	return cmp.Or(
		cmp.Compare(boolInt(a.RemainingMinutes == nil), boolInt(b.RemainingMinutes == nil)),
		cmp.Compare(remainingOf(a), remainingOf(b)),
		cmp.Compare(b.DwellMinutes, a.DwellMinutes),
		cmp.Compare(b.Constraint.weight(), a.Constraint.weight()),
		cmp.Compare(a.TrailerID, b.TrailerID),
	)
}

func remainingOf(r Row) int64 {
	if r.RemainingMinutes == nil {
		return 0
	}
	return *r.RemainingMinutes
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
