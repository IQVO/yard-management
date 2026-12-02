package usecases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/inspection"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardcheck"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
	"github.com/claudioed/yard-management/internal/domain/yardpolicy"
	"github.com/claudioed/yard-management/internal/domain/yardvisit"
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

// --- YF-36: pickup preparation plan --------------------------------------------

// PickupPlanInput names the pickup: exactly one of AppointmentID and TrailerID, and
// the instant the carrier is due.
type PickupPlanInput struct {
	AppointmentID string
	TrailerID     string
	PickupAt      time.Time
}

// ProposePickupPlan chooses the trailer of a pickup and lists the steps that prepare it
// (YF-36): the inspections the site policy still requires, the seal check, the move to a
// door, each timed backward from the pickup. The plan escalates when a person must decide:
// no trailer, a held or already moving or departed trailer, no door, or no sequence that
// fits before the pickup. It is advice: the person carries each step out through the L3
// tool it names (open_inspection, record_seal, request_move); nothing is written here.
func (y *Yard) ProposePickupPlan(ctx context.Context, in PickupPlanInput) (views.PickupPlan, error) {
	now := y.now()
	appointmentID, trailerID := strings.TrimSpace(in.AppointmentID), strings.TrimSpace(in.TrailerID)
	switch {
	case (appointmentID == "") == (trailerID == ""):
		return views.PickupPlan{}, shared.Invalid("give exactly one of appointmentId and trailerId")
	case in.PickupAt.IsZero() || !in.PickupAt.After(now):
		return views.PickupPlan{}, shared.Invalid("pickupAt must be an instant after now")
	}
	pickup := in.PickupAt.UTC()
	out := views.PickupPlan{AsOf: now, PickupAt: pickup, AppointmentID: ptr(appointmentID), Steps: []views.PickupStep{}, EscalationReasons: []string{}}

	tr, appt, blockers, err := y.pickupTrailer(ctx, appointmentID, trailerID)
	if err != nil {
		return views.PickupPlan{}, err
	}
	if appt != nil {
		out.SiteID = ptr(appt.SiteID)
	}
	var needs []yardplan.Need
	if tr != nil {
		out.SiteID = ptr(tr.SiteID())
		var door string
		needs, door, blockers, err = y.pickupNeeds(ctx, tr, appt, pickup, blockers)
		if err != nil {
			return views.PickupPlan{}, err
		}
		s := tr.Snapshot()
		out.Trailer = &views.PickupTrailer{TrailerID: s.ID, UnitNumber: s.Number, Kind: s.Kind, State: string(s.State), Location: s.Location.Ptr(), LoadState: s.LoadState, Hold: ptr(string(s.Hold))}
		out.DoorCode = ptr(door)
	}
	plan := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: now, PickupAt: pickup, Needs: needs, Blockers: blockers})
	out.Steps = make([]views.PickupStep, 0, len(plan.Steps))
	for _, st := range plan.Steps {
		out.Steps = append(out.Steps, pickupStepView(st, out.Trailer, out.DoorCode, pickup))
	}
	out.RequiredMinutes, out.AvailableMinutes, out.SlackMinutes, out.ShortfallMinutes = plan.RequiredMinutes, plan.AvailableMinutes, plan.SlackMinutes, plan.ShortfallMinutes
	out.Escalate = plan.Escalate
	for _, r := range plan.Reasons {
		out.EscalationReasons = append(out.EscalationReasons, string(r))
	}
	return out, nil
}

// pickupTrailer chooses the trailer: the one named, or the one that came for the
// appointment. No trailer is a blocker, not an error, except an explicit trailer id the
// yard has never seen (ErrTrailerNotFound).
func (y *Yard) pickupTrailer(ctx context.Context, appointmentID, trailerID string) (*trailer.Trailer, *views.Appointment, []yardplan.Blocker, error) {
	if trailerID != "" {
		tr, err := y.loadTrailer(ctx, trailerID)
		return tr, nil, nil, err
	}
	appt, ok, err := y.d.Appointments.Get(ctx, appointmentID)
	if err != nil {
		return nil, nil, nil, err
	}
	if !ok {
		return nil, nil, []yardplan.Blocker{yardplan.BlockerUnknownAppointment}, nil
	}
	tr, err := y.d.Trailers.FindByAppointment(ctx, appointmentID)
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return nil, &appt, []yardplan.Blocker{yardplan.BlockerNoTrailerForAppointment}, nil
	case err != nil:
		return nil, nil, nil, err
	}
	return tr, &appt, nil, nil
}

// pickupNeeds reads what the chosen trailer still needs and the blockers it raises.
func (y *Yard) pickupNeeds(ctx context.Context, tr *trailer.Trailer, appt *views.Appointment, pickup time.Time, blockers []yardplan.Blocker) ([]yardplan.Need, string, []yardplan.Blocker, error) {
	s := tr.Snapshot()
	if s.State == trailer.Departed {
		return nil, "", append(blockers, yardplan.BlockerTrailerNotOnSite), nil
	}
	if s.Hold != "" {
		blockers = append(blockers, yardplan.BlockerTrailerOnHold)
	}
	open, err := y.openMoveID(ctx, s.ID)
	if err != nil {
		return nil, "", nil, err
	}
	if open != "" {
		blockers = append(blockers, yardplan.BlockerTrailerHasOpenMove)
	}
	pol, err := y.policyOf(ctx, s.SiteID)
	if err != nil {
		return nil, "", nil, err
	}
	pending, err := y.pendingInspections(ctx, tr, pol)
	if err != nil {
		return nil, "", nil, err
	}
	docked := s.State == trailer.Docked
	door := ""
	switch {
	case docked:
		door = s.Location.Code
	case s.Hold == "" && open == "":
		if door, err = y.pickupDoor(ctx, tr, appt, pickup); err != nil {
			return nil, "", nil, err
		}
		if door == "" {
			blockers = append(blockers, yardplan.BlockerNoDoorAvailable)
		}
	}
	needs := yardplan.PlanNeeds(yardplan.TrailerFacts{
		Docked: docked, Loaded: s.LoadState != shared.LoadEmpty, SealRecorded: s.SealNumber != "", Pending: pending,
		LeaseSeconds: int(pol.Lease() / time.Second),
	})
	return needs, door, blockers, nil
}

// pendingInspections are the inspections the site policy requires before the trailer
// docks and before it leaves, that it has not passed. The load gate is not planned: the
// plan does not sequence the loading itself.
func (y *Yard) pendingInspections(ctx context.Context, tr *trailer.Trailer, pol *yardpolicy.Policy) ([]yardplan.PendingInspection, error) {
	var out []yardplan.PendingInspection
	var records []inspection.Record
	loaded := false
	for _, gate := range []shared.Gate{shared.GatePreDock, shared.GatePreDeparture} {
		rules := pol.InspectionRules(gate, tr.Purpose(), tr.Kind())
		if len(rules) == 0 {
			continue
		}
		if !loaded {
			var err error
			if records, err = y.d.Inspections.Completed(ctx, tr.ID()); err != nil {
				return nil, err
			}
			loaded = true
		}
		for _, r := range rules {
			if inspection.Judge(gate, r.TemplateID, records) != nil {
				out = append(out, yardplan.PendingInspection{Gate: gate, TemplateID: r.TemplateID})
			}
		}
	}
	return out, nil
}

// pickupDoor is the door the plan proposes: the appointment's own door when the trailer
// may take it, else the first free door of the site, by code, that it may take. The
// closure of a door is judged at the pickup time. "" when no door will do.
func (y *Yard) pickupDoor(ctx context.Context, tr *trailer.Trailer, appt *views.Appointment, pickup time.Time) (string, error) {
	var codes []string
	if appt != nil && appt.DoorCode != "" {
		codes = append(codes, appt.DoorCode)
	}
	locs, err := y.d.Locations.ListBySite(ctx, tr.SiteID())
	if err != nil {
		return "", err
	}
	for _, l := range locs {
		if l.Kind == shared.Door && (len(codes) == 0 || l.Code != codes[0]) {
			codes = append(codes, l.Code)
		}
	}
	for _, code := range codes {
		loc := shared.Location{Kind: shared.Door, Code: code}
		ok, err := y.placeable(ctx, tr, loc, pickup)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		_, err = y.d.Moves.FindOpenByDestination(ctx, loc)
		switch {
		case errors.Is(err, ports.ErrNotFound):
			return code, nil
		case err != nil:
			return "", err
		}
	}
	return "", nil
}

// The L3 tools a plan step names (docs/adr/0007, 0015) and the authority they carry.
const (
	toolOpenInspection = "open_inspection"
	toolRecordSeal     = "record_seal"
	toolRequestMove    = "request_move"
	toolAuthority      = "L3"
)

func pickupStepView(st yardplan.Step, tr *views.PickupTrailer, door *string, pickup time.Time) views.PickupStep {
	v := views.PickupStep{
		Sequence: st.Sequence, Kind: string(st.Kind), StartBy: st.StartBy, FinishBy: st.FinishBy, Minutes: st.Minutes,
		DurationSource: string(st.Source), Detail: st.Detail, Authority: toolAuthority, Arguments: map[string]any{},
	}
	if tr == nil {
		return v
	}
	v.Arguments["trailerId"] = tr.TrailerID
	switch st.Kind {
	case yardplan.StepInspection:
		v.Tool = toolOpenInspection
		v.Arguments["templateId"], v.Arguments["gate"] = st.TemplateID, string(st.Gate)
	case yardplan.StepSealCheck:
		v.Tool = toolRecordSeal
		v.Arguments["state"] = "INTACT"
	case yardplan.StepMoveToDoor:
		v.Tool = toolRequestMove
		v.Arguments["reason"] = "TO_DOOR"
		v.Arguments["dueBy"] = pickup.UTC().Format(time.RFC3339)
		if door != nil {
			v.Arguments["to"] = map[string]any{"kind": string(shared.Door), "code": *door}
		}
	}
	return v
}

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
