package usecases

import (
	"context"
	"errors"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardcheck"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
	"github.com/claudioed/yard-management/internal/domain/yardvisit"
)

// --- YF-37: gate-record gap reconciliation -------------------------------------

// ListGateRecordGaps lists where the gate record of a site does not add up (YF-37): the
// visits still CHECKED_IN past the policy time (a missed check-out scan), and the units a
// closed yard check saw that the board does not hold. Each finding carries its evidence:
// ids and recorded timestamps. It corrects nothing. An unknown site is ErrSiteNotFound.
func (y *Yard) ListGateRecordGaps(ctx context.Context, siteID string) (views.GateRecordGaps, error) {
	locs, err := y.d.Locations.ListBySite(ctx, siteID)
	if err != nil {
		return views.GateRecordGaps{}, err
	}
	if len(locs) == 0 {
		return views.GateRecordGaps{}, ErrSiteNotFound
	}
	pol, err := y.policyOf(ctx, siteID)
	if err != nil {
		return views.GateRecordGaps{}, err
	}
	now := y.now()
	clock := clockOf(pol)
	open, truncated, err := y.openVisits(ctx, siteID)
	if err != nil {
		return views.GateRecordGaps{}, err
	}
	visitGaps := yardplan.FindMissingCheckOuts(open, clock, now)
	onSite, err := y.d.Trailers.ListOnSite(ctx, siteID)
	if err != nil {
		return views.GateRecordGaps{}, err
	}
	units := make([]string, 0, len(onSite))
	for _, tr := range onSite {
		units = append(units, tr.UnitNumber())
	}
	checks, err := y.d.Checks.ListClosedBySite(ctx, siteID, GapYardCheckLookback)
	if err != nil {
		return views.GateRecordGaps{}, err
	}
	out := views.GateRecordGaps{
		SiteID: siteID, AsOf: now, Policy: views.GatePolicy{Declared: pol.Declared(), FreeTimeMinutes: freeTimeOf(pol)},
		MissingCheckOuts: make([]views.CheckOutGap, 0, len(visitGaps.Gaps)), UnjudgedVisitIDs: visitGaps.Unjudged,
		CheckedYardChecks: len(checks), Truncated: truncated,
	}
	for _, g := range visitGaps.Gaps {
		out.MissingCheckOuts = append(out.MissingCheckOuts, views.CheckOutGap{
			Code: string(g.Code), VisitID: g.VisitID, ArrivedAt: g.ArrivedAt, MinutesOnSite: g.MinutesOnSite, LimitMinutes: g.LimitMinutes,
			OverMinutes: g.OverMinutes, LimitSource: string(g.LimitSource), TrailerIDs: strs(g.TrailerIDs),
		})
	}
	unseen := yardplan.FindUnseenOnBoard(sightingsOf(checks), units)
	out.UnseenTrailers = make([]views.UnseenTrailer, 0, len(unseen))
	for _, u := range unseen {
		out.UnseenTrailers = append(out.UnseenTrailers, views.UnseenTrailer{Code: string(u.Code), UnitNumber: u.UnitNumber, YardCheckID: u.YardCheckID, LocationCode: u.LocationCode, SeenAt: u.SeenAt})
	}
	return out, nil
}

// openVisits lists the CHECKED_IN visits of the site with the kinds of the trailers they
// brought; truncated is true when the paging bound cut the list.
func (y *Yard) openVisits(ctx context.Context, siteID string) ([]yardplan.OpenVisit, bool, error) {
	var out []yardplan.OpenVisit
	var after *views.Key
	for page := 0; page < gapVisitPages; page++ {
		p, err := y.ListVisits(ctx, views.VisitFilter{SiteID: siteID, State: string(yardvisit.CheckedIn)}, after, MaxPageSize)
		if err != nil {
			return nil, false, err
		}
		for _, v := range p.Items {
			kinds, err := y.visitKinds(ctx, v.TrailersIn)
			if err != nil {
				return nil, false, err
			}
			out = append(out, yardplan.OpenVisit{VisitID: v.VisitID, ArrivedAt: v.ArrivedAt, TrailerIDs: v.TrailersIn, Kinds: kinds})
		}
		if p.Next == nil {
			return out, false, nil
		}
		after = p.Next
	}
	return out, true, nil
}

func (y *Yard) visitKinds(ctx context.Context, trailerIDs []string) ([]shared.TrailerKind, error) {
	kinds := make([]shared.TrailerKind, 0, len(trailerIDs))
	for _, id := range trailerIDs {
		tr, err := y.d.Trailers.FindByID(ctx, id)
		if errors.Is(err, ports.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		kinds = append(kinds, tr.Kind())
	}
	return kinds, nil
}

func sightingsOf(checks []*yardcheck.Check) []yardplan.Sighting {
	var out []yardplan.Sighting
	for _, c := range checks {
		s := c.Snapshot()
		for _, d := range s.Discrepancies {
			if d.Kind == yardcheck.Unexpected {
				out = append(out, yardplan.Sighting{YardCheckID: s.ID, ClosedAt: s.ClosedAt, LocationCode: d.LocationCode, UnitNumber: d.UnitNumber})
			}
		}
	}
	return out
}

// --- YF-38: time-on-site check -------------------------------------------------

// CheckTimeOnSite states the time the gate record supports for a visit (YF-38): the
// recorded gate-in, the gate-out or still-on-site, the whole minutes, and the events with
// their timestamps. With a claimed figure it also returns the difference in minutes
// (claimed minus recorded) and a verdict, never an amount. An unknown visit is
// ErrVisitNotFound; a negative or absurd claim is a validation error.
func (y *Yard) CheckTimeOnSite(ctx context.Context, visitID string, claimedMinutes *int64) (views.TimeOnSite, error) {
	v, err := y.GetVisit(ctx, visitID)
	if err != nil {
		return views.TimeOnSite{}, err
	}
	stay := yardplan.Stay{VisitID: v.VisitID, GateIn: v.ArrivedAt}
	events := []views.SiteEvent{{Event: "VisitCheckedIn", At: v.ArrivedAt}}
	switch v.State {
	case string(yardvisit.CheckedIn):
		stay.Status = yardplan.StatusOnSite
	case string(yardvisit.CheckedOut):
		stay.Status = yardplan.StatusCheckedOut
		if v.DepartedAt != nil {
			stay.GateOut = *v.DepartedAt
			events = append(events, views.SiteEvent{Event: "VisitCheckedOut", At: *v.DepartedAt})
		}
	default:
		stay.Status = yardplan.StatusRejected
		events[0].Event = "VisitRejected"
	}
	res, err := yardplan.CheckTimeOnSite(stay, claimedMinutes, y.now())
	if err != nil {
		return views.TimeOnSite{}, err
	}
	out := views.TimeOnSite{
		VisitID: res.VisitID, SiteID: v.SiteID, Status: string(res.Status), GateIn: res.GateIn, GateOut: res.GateOut, AsOf: res.AsOf,
		RecordedMinutes: res.RecordedMinutes, Events: events, ClaimedMinutes: res.ClaimedMinutes, DifferenceMinutes: res.DifferenceMinutes,
	}
	if res.ClaimedMinutes != nil {
		verdict := string(res.Verdict)
		out.Verdict = &verdict
	}
	return out, nil
}
