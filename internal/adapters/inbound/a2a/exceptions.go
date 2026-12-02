package a2a

import (
	"fmt"
	"sort"
	"time"

	"github.com/claudioed/yard-management/internal/application/views"
)

// The exception kinds, in rank order: a hold stops the trailer's work, an
// overdue move is work already late, an expired lease is work nobody is doing.
const (
	kindHold         = "trailer_on_hold"
	kindMoveOverdue  = "move_overdue"
	kindLeaseExpired = "lease_expired"
)

// kindOrder ranks the kinds; lower is more urgent.
var kindOrder = map[string]int{kindHold: 0, kindMoveOverdue: 1, kindLeaseExpired: 2}

// holdWeight orders the hold reasons by what they put at risk, highest first. A
// reason this table does not know ranks last of the holds (weight 0): a new
// reason is still listed, never dropped.
var holdWeight = map[string]int{"SECURITY": 5, "SEAL_BROKEN": 4, "DAMAGED": 3, "NOT_FOUND": 2, "QUALITY": 1}

// exceptionDTO is one thing that needs attention. Rank is 1-based and decided by
// code: kind, then (for holds) the reason's weight, then minutes, longest first,
// then the trailer id, so the same yard always ranks the same way.
type exceptionDTO struct {
	Rank       int          `json:"rank"`
	Kind       string       `json:"kind"`
	TrailerID  string       `json:"trailerId"`
	UnitNumber string       `json:"unitNumber"`
	Location   *locationDTO `json:"location"`
	Reason     string       `json:"reason,omitempty"`
	MoveID     string       `json:"moveId,omitempty"`
	// Minutes is the dwell on site for a hold, the minutes past dueBy for an
	// overdue move and the minutes past the lease for an expired lease.
	Minutes int    `json:"minutes"`
	Detail  string `json:"detail"`

	weight int
}

// rankExceptions derives the exceptions of trailers and open moves at instant
// now and ranks them. It needs no policy or threshold: a hold, a dueBy in the
// past and an expired lease are facts the read use cases already carry. moves may
// be nil (a single-trailer answer knows its open move id only, not its due time).
func rankExceptions(trailers []views.Trailer, moves []views.Move, now time.Time) []exceptionDTO {
	byID := make(map[string]views.Trailer, len(trailers))
	out := []exceptionDTO{}
	for _, t := range trailers {
		byID[t.TrailerID] = t
		if e, ok := holdException(t, now); ok {
			out = append(out, e)
		}
	}
	for _, m := range moves {
		out = append(out, moveExceptions(m, byID[m.TrailerID], now)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return moreUrgent(out[i], out[j]) })
	for i := range out {
		out[i].Rank = i + 1
	}
	return out
}

// holdException is the exception of a trailer that is on hold and still on site.
func holdException(t views.Trailer, now time.Time) (exceptionDTO, bool) {
	if t.Hold == nil || t.State == "DEPARTED" {
		return exceptionDTO{}, false
	}
	e := exceptionDTO{
		Kind: kindHold, TrailerID: t.TrailerID, UnitNumber: t.UnitNumber, Location: locationOf(t.Location), Reason: *t.Hold,
		Minutes: minutesBetween(t.ArrivedAt, now), weight: holdWeight[*t.Hold],
	}
	e.Detail = fmt.Sprintf("%s on %s hold, %d min on site", t.UnitNumber, *t.Hold, e.Minutes)
	if t.DoorWork != nil {
		e.Detail += ", door work " + *t.DoorWork + " blocked"
	}
	return e, true
}

// moveExceptions are the exceptions of one open move: past its dueBy, and/or its
// hostler lease expired. t is the move's trailer (zero when it is not in the list).
func moveExceptions(m views.Move, t views.Trailer, now time.Time) []exceptionDTO {
	var out []exceptionDTO
	base := exceptionDTO{TrailerID: m.TrailerID, UnitNumber: t.UnitNumber, Location: locationOf(t.Location), MoveID: m.MoveID}
	if m.Priority.DueBy != nil && m.Priority.DueBy.Before(now) && (m.State == "REQUESTED" || m.State == "CLAIMED") {
		e := base
		e.Kind, e.Minutes = kindMoveOverdue, minutesBetween(*m.Priority.DueBy, now)
		e.Detail = fmt.Sprintf("move %s of %s to %s %s is %d min past its dueBy", m.MoveID, label(t, m), m.To.Kind, m.To.Code, e.Minutes)
		out = append(out, e)
	}
	if m.State == "CLAIMED" && m.LeaseExpiresAt != nil && m.LeaseExpiresAt.Before(now) {
		e := base
		e.Kind, e.Minutes = kindLeaseExpired, minutesBetween(*m.LeaseExpiresAt, now)
		e.Detail = fmt.Sprintf("the lease of move %s of %s expired %d min ago", m.MoveID, label(t, m), e.Minutes)
		out = append(out, e)
	}
	return out
}

// moreUrgent orders two exceptions: kind, then (for holds) the reason's weight,
// then minutes, longest first, then the trailer id and the move id.
func moreUrgent(a, b exceptionDTO) bool {
	switch {
	case kindOrder[a.Kind] != kindOrder[b.Kind]:
		return kindOrder[a.Kind] < kindOrder[b.Kind]
	case a.weight != b.weight:
		return a.weight > b.weight
	case a.Minutes != b.Minutes:
		return a.Minutes > b.Minutes
	case a.TrailerID != b.TrailerID:
		return a.TrailerID < b.TrailerID
	}
	return a.MoveID < b.MoveID
}

// label names a trailer by its unit number, or by its move's trailer id when the
// trailer is not in the list.
func label(t views.Trailer, m views.Move) string {
	if t.UnitNumber != "" {
		return t.UnitNumber
	}
	return m.TrailerID
}
