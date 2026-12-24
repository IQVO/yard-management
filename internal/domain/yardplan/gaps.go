package yardplan

import (
	"cmp"
	"slices"
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// GapCode names the kind of a gate-record gap.
type GapCode string

// The gap codes.
const (
	// GapCheckOutMissing: a visit is still CHECKED_IN past the policy time, so its
	// check-out scan was probably missed.
	GapCheckOutMissing GapCode = "CHECKOUT_MISSING_PAST_POLICY_TIME"
	// GapSeenAbsentFromBoard: a closed yard check saw a unit the board does not hold.
	GapSeenAbsentFromBoard GapCode = "SEEN_BY_YARD_CHECK_ABSENT_FROM_BOARD"
)

// LimitSource says which policy number a visit was judged against.
type LimitSource string

// The limit sources.
const (
	LimitFreeTime       LimitSource = "FREE_TIME"
	LimitDwellThreshold LimitSource = "DWELL_THRESHOLD"
)

// OpenVisit is a visit still CHECKED_IN: the facts the check-out gap rule reads.
type OpenVisit struct {
	VisitID    string
	ArrivedAt  time.Time
	TrailerIDs []string
	// Kinds are the kinds of the trailers the visit brought.
	Kinds []shared.TrailerKind
}

// VisitGap is a visit whose check-out is missing past the policy time, with its
// evidence.
type VisitGap struct {
	Code          GapCode
	VisitID       string
	ArrivedAt     time.Time
	MinutesOnSite int64
	LimitMinutes  int64
	OverMinutes   int64
	LimitSource   LimitSource
	TrailerIDs    []string
}

// VisitGaps is the answer of FindMissingCheckOuts.
type VisitGaps struct {
	Gaps []VisitGap
	// Unjudged are the open visits the policy has no number to judge (no free
	// time, and no dwell threshold for any trailer kind the visit brought). They
	// are named so that "no gap" is never read as "checked".
	Unjudged []string
}

// VisitLimit is the policy time a visit may stay CHECKED_IN: the detention free
// time when the site declares one, otherwise the longest dwell threshold among
// the kinds of the trailers it brought (a kind without a threshold is ignored).
// ok is false when the policy has no number for the visit.
func VisitLimit(clock Clock, kinds []shared.TrailerKind) (limit int64, source LimitSource, ok bool) {
	if clock.FreeTimeMinutes > 0 {
		return int64(clock.FreeTimeMinutes), LimitFreeTime, true
	}
	for _, k := range kinds {
		limit = max(limit, clock.DwellThresholdMinutes[k])
	}
	if limit > 0 {
		return limit, LimitDwellThreshold, true
	}
	return 0, "", false
}

// FindMissingCheckOuts lists the open visits that stayed past the policy time
// (YF-37): minutes on site strictly greater than the limit. The most over first,
// then by visit id.
func FindMissingCheckOuts(visits []OpenVisit, clock Clock, now time.Time) VisitGaps {
	out := VisitGaps{Gaps: []VisitGap{}, Unjudged: []string{}}
	for _, v := range visits {
		limit, source, ok := VisitLimit(clock, v.Kinds)
		if !ok {
			out.Unjudged = append(out.Unjudged, v.VisitID)
			continue
		}
		minutes := DwellMinutes(v.ArrivedAt, now)
		if minutes <= limit {
			continue
		}
		out.Gaps = append(out.Gaps, VisitGap{
			Code: GapCheckOutMissing, VisitID: v.VisitID, ArrivedAt: v.ArrivedAt.UTC(), MinutesOnSite: minutes,
			LimitMinutes: limit, OverMinutes: minutes - limit, LimitSource: source, TrailerIDs: slices.Clone(v.TrailerIDs),
		})
	}
	slices.SortFunc(out.Gaps, func(a, b VisitGap) int {
		return cmp.Or(cmp.Compare(b.OverMinutes, a.OverMinutes), cmp.Compare(a.VisitID, b.VisitID))
	})
	slices.Sort(out.Unjudged)
	return out
}

// Sighting is a unit a closed yard check found that the model did not know on
// site (an UNEXPECTED discrepancy), with the check that saw it.
type Sighting struct {
	YardCheckID  string
	ClosedAt     time.Time
	LocationCode string
	UnitNumber   string
}

// UnseenTrailer is a unit a yard check saw that the board does not hold.
type UnseenTrailer struct {
	Code         GapCode
	UnitNumber   string
	YardCheckID  string
	LocationCode string
	// SeenAt is when the check that saw it closed (a check records no per-sighting time).
	SeenAt time.Time
}

// FindUnseenOnBoard keeps the sightings whose unit number is not among the units
// on the board now, one row per unit (its latest sighting; the smaller check id
// at the same instant). A sighting without a unit number is not a trailer and is
// skipped. Newest first, then by unit number.
func FindUnseenOnBoard(sightings []Sighting, onBoardUnits []string) []UnseenTrailer {
	onBoard := make(map[string]bool, len(onBoardUnits))
	for _, u := range onBoardUnits {
		onBoard[u] = true
	}
	latest := map[string]Sighting{}
	for _, s := range sightings {
		if s.UnitNumber == "" || onBoard[s.UnitNumber] {
			continue
		}
		if prev, seen := latest[s.UnitNumber]; !seen || newerSighting(s, prev) {
			latest[s.UnitNumber] = s
		}
	}
	out := make([]UnseenTrailer, 0, len(latest))
	for _, s := range latest {
		out = append(out, UnseenTrailer{Code: GapSeenAbsentFromBoard, UnitNumber: s.UnitNumber, YardCheckID: s.YardCheckID, LocationCode: s.LocationCode, SeenAt: s.ClosedAt.UTC()})
	}
	slices.SortFunc(out, func(a, b UnseenTrailer) int {
		return cmp.Or(b.SeenAt.Compare(a.SeenAt), cmp.Compare(a.UnitNumber, b.UnitNumber))
	})
	return out
}

// newerSighting orders two sightings of one unit: the later check, the smaller id on a tie.
func newerSighting(a, b Sighting) bool {
	return cmp.Or(a.ClosedAt.Compare(b.ClosedAt), cmp.Compare(b.YardCheckID, a.YardCheckID), cmp.Compare(b.LocationCode, a.LocationCode)) == 1
}
