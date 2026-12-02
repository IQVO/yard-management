package usecases

import (
	"context"
	"fmt"
	"time"

	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
	"github.com/claudioed/yard-management/internal/domain/yardpolicy"
)

// The four agent features of ADR 0021 (plan items YF-35 to YF-38). Each reads the
// existing read models (board, trailers, visits, yard checks, policy) and hands the
// facts to a pure function of internal/domain/yardplan; none writes, publishes an event
// or calls another context.

const (
	// GapYardCheckLookback is how many of a site's latest closed yard checks
	// ListGateRecordGaps reads for units seen but absent from the board.
	GapYardCheckLookback = 5
	// gapVisitPages bounds the paging over a site's open visits (500 a page).
	gapVisitPages = 20
)

// clockOf is the part of a policy that measures time on site.
func clockOf(pol *yardpolicy.Policy) yardplan.Clock {
	c := yardplan.Clock{FreeTimeMinutes: pol.FreeTimeMinutes(), DwellThresholdMinutes: map[shared.TrailerKind]int64{}}
	for _, k := range shared.TrailerKinds {
		if m := pol.DwellThreshold(k); m > 0 {
			c.DwellThresholdMinutes[k] = m
		}
	}
	return c
}

func freeTimeOf(pol *yardpolicy.Policy) *int {
	if m := pol.FreeTimeMinutes(); m > 0 {
		return &m
	}
	return nil
}

// --- YF-35: next-door priority recommendation ----------------------------------

// RecommendNextDoor ranks the trailers waiting in the yard for the next free door
// (YF-35): by the minutes left on the site's free time (or the dwell threshold of the
// kind when the policy has no free time), then dwell, then placement constraint, then
// trailer id. Held trailers and trailers with an open move are listed apart with the
// reason. It recommends and changes nothing; the dock lead decides. An unknown site is
// ErrSiteNotFound.
func (y *Yard) RecommendNextDoor(ctx context.Context, siteID string) (views.NextDoor, error) {
	board, err := y.GetYardBoard(ctx, siteID)
	if err != nil {
		return views.NextDoor{}, err
	}
	pol, err := y.policyOf(ctx, siteID)
	if err != nil {
		return views.NextDoor{}, err
	}
	onSite, err := y.d.Trailers.ListOnSite(ctx, siteID)
	if err != nil {
		return views.NextDoor{}, err
	}
	now := board.AsOf
	free := freeDoors(board)
	byID := map[string]*trailer.Trailer{}
	opening := map[string]bool{}
	for _, m := range board.OpenMoves {
		opening[m.TrailerID] = true
	}
	var waiting []yardplan.Waiting
	for _, tr := range onSite {
		s := tr.Snapshot()
		if s.State != trailer.Parked && s.State != trailer.InMove {
			continue // a docked trailer is not waiting for a door
		}
		byID[s.ID] = tr
		waiting = append(waiting, yardplan.Waiting{
			TrailerID: s.ID, UnitNumber: s.Number, Kind: s.Kind, ArrivedAt: s.ArrivedAt, Hold: string(s.Hold),
			OpenMove: opening[s.ID] || s.State == trailer.InMove, HazmatClass: s.Classification.HazmatClass,
			NeedsTemperatureControl: s.Classification.RequiresTemperatureControl,
		})
	}
	ranking := yardplan.RankNextDoor(waiting, clockOf(pol), now)
	out := views.NextDoor{
		SiteID: siteID, AsOf: now, Policy: views.NextDoorPolicy{Declared: pol.Declared(), FreeTimeMinutes: freeTimeOf(pol)},
		FreeDoors: freeDoorViews(free), Ranked: make([]views.NextDoorRow, 0, len(ranking.Rows)), Excluded: make([]views.NextDoorExcluded, 0, len(ranking.Excluded)),
	}
	for _, r := range ranking.Rows {
		row, err := y.nextDoorRow(ctx, byID[r.TrailerID], r, free, pol, now)
		if err != nil {
			return views.NextDoor{}, err
		}
		out.Ranked = append(out.Ranked, row)
	}
	for _, x := range ranking.Excluded {
		out.Excluded = append(out.Excluded, views.NextDoorExcluded{TrailerID: x.TrailerID, UnitNumber: x.UnitNumber, ReasonCode: string(x.Reason), Detail: x.Detail})
	}
	return out, nil
}

// freeDoors are the doors of the board that are open, hold no trailer and are not
// the destination of an open move.
func freeDoors(b views.YardBoard) []views.BoardPlace {
	reserved := map[string]bool{}
	for _, m := range b.OpenMoves {
		if m.To.Kind == shared.Door {
			reserved[m.To.Code] = true
		}
	}
	out := []views.BoardPlace{}
	for _, d := range b.Doors {
		if d.Trailer == nil && !d.Closed && !reserved[d.Code] {
			out = append(out, d)
		}
	}
	return out
}

func freeDoorViews(free []views.BoardPlace) []views.FreeDoor {
	out := make([]views.FreeDoor, 0, len(free))
	for _, d := range free {
		out = append(out, views.FreeDoor{Code: d.Code, DockFlow: d.DockFlow})
	}
	return out
}

func (y *Yard) nextDoorRow(ctx context.Context, tr *trailer.Trailer, r yardplan.Row, free []views.BoardPlace, pol *yardpolicy.Policy, now time.Time) (views.NextDoorRow, error) {
	s := tr.Snapshot()
	eligible := []string{}
	for _, d := range free {
		ok, err := y.placeable(ctx, tr, shared.Location{Kind: shared.Door, Code: d.Code}, now)
		if err != nil {
			return views.NextDoorRow{}, err
		}
		if ok {
			eligible = append(eligible, d.Code)
		}
	}
	pending := y.judgeInspections(ctx, tr, pol, shared.GatePreDock) != nil
	return views.NextDoorRow{
		Rank: r.Rank, TrailerID: r.TrailerID, UnitNumber: r.UnitNumber, Kind: r.Kind, State: string(s.State), Location: s.Location.Ptr(), ArrivedAt: r.ArrivedAt,
		DwellMinutes: r.DwellMinutes, RemainingMinutes: r.RemainingMinutes, Basis: string(r.Basis), ReasonCode: string(r.Reason), Constraint: ptr(string(r.Constraint)),
		EligibleFreeDoors: eligible, PreDockInspectionPending: pending, Detail: nextDoorDetail(r),
	}, nil
}

// placeable reports whether the placement rules of the trailer accept loc now. A
// read failure is an error; a rule that says no is false.
func (y *Yard) placeable(ctx context.Context, tr *trailer.Trailer, loc shared.Location, at time.Time) (bool, error) {
	p, err := y.placementFor(ctx, tr, loc, at)
	if err != nil {
		return false, err
	}
	return tr.CanPlaceAt(p) == nil, nil
}

func nextDoorDetail(r yardplan.Row) string {
	switch r.Basis {
	case yardplan.BasisFreeTime:
		return fmt.Sprintf("%s: %d min on site, %d min of free time left", r.UnitNumber, r.DwellMinutes, *r.RemainingMinutes)
	case yardplan.BasisDwellThreshold:
		return fmt.Sprintf("%s: %d min on site, %d min left before the %s dwell threshold (no free time declared)", r.UnitNumber, r.DwellMinutes, *r.RemainingMinutes, r.Kind)
	}
	return fmt.Sprintf("%s: %d min on site; the policy has no free time or %s dwell threshold to measure against", r.UnitNumber, r.DwellMinutes, r.Kind)
}
