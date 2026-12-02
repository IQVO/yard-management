package usecases_test

import (
	"slices"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/inspection"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardpolicy"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

func rankedIDs(n views.NextDoor) []string {
	out := make([]string, 0, len(n.Ranked))
	for _, r := range n.Ranked {
		out = append(out, r.TrailerID)
	}
	return out
}

func doorCodes(n views.NextDoor) []string {
	out := make([]string, 0, len(n.FreeDoors))
	for _, d := range n.FreeDoors {
		out = append(out, d.Code)
	}
	return out
}

// threeWaiting parks three trailers an hour, half an hour and no time apart under a 120 minute free
// time, then moves the clock to T0+120: A has 0 minutes left, B 60, C 90.
func threeWaiting(t *testing.T) (e *yardtest.Env, a, b, c views.Trailer) {
	t.Helper()
	e = yardEnv()
	declare(t, e, func(in *policyInput) { in.FreeTimeMinutes = 120 })
	a = parked(t, e, "PLATE1", "T1")
	e.Store.Advance(60 * time.Minute)
	b = parked(t, e, "PLATE2", "T2")
	e.Store.Advance(30 * time.Minute)
	c = parked(t, e, "PLATE3", "T3")
	e.Store.Advance(30 * time.Minute)
	return e, a, b, c
}

func TestRecommendNextDoorRanksWaitingTrailersByRemainingFreeTime(t *testing.T) {
	e, a, b, c := threeWaiting(t)
	events := len(e.Store.EventNames())
	got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
	must(t, err)
	if want := []string{a.TrailerID, b.TrailerID, c.TrailerID}; !slices.Equal(rankedIDs(got), want) {
		t.Fatalf("ranked = %v, want %v", rankedIDs(got), want)
	}
	checkRankedRows(t, got)
	if !got.Policy.Declared || got.Policy.FreeTimeMinutes == nil || *got.Policy.FreeTimeMinutes != 120 || got.SiteID != "WH1" || !got.AsOf.Equal(e.Store.Now()) {
		t.Fatalf("header = %+v", got)
	}
	if len(got.Excluded) != 0 {
		t.Fatalf("excluded = %+v", got.Excluded)
	}
	if after := len(e.Store.EventNames()); after != events {
		t.Fatalf("a recommendation raised %d events", after-events)
	}
}

func checkRankedRows(t *testing.T, got views.NextDoor) {
	t.Helper()
	first := got.Ranked[0]
	if first.Rank != 1 || first.DwellMinutes != 120 || first.RemainingMinutes == nil || *first.RemainingMinutes != 0 || first.Basis != "FREE_TIME" || first.ReasonCode != "FREE_TIME_EXHAUSTED" {
		t.Fatalf("first row = %+v", first)
	}
	if last := got.Ranked[2]; *last.RemainingMinutes != 90 || last.ReasonCode != "FREE_TIME_RUNNING" || last.State != "PARKED" || last.Location == nil || last.Constraint != nil {
		t.Fatalf("last row = %+v", last)
	}
}

func TestRecommendNextDoorOffersTheFreeDoorsEachTrailerMayTake(t *testing.T) {
	e, a, _, _ := threeWaiting(t)
	got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
	must(t, err)
	if want := []string{"WH1-D1", "WH1-D2", "WH1-D3"}; !slices.Equal(doorCodes(got), want) {
		t.Fatalf("free doors = %v, want %v", doorCodes(got), want)
	}
	if got.FreeDoors[1].DockFlow == nil || *got.FreeDoors[1].DockFlow != "Outbound" {
		t.Fatalf("free door D2 = %+v", got.FreeDoors[1])
	}
	// Walk-ins with no ASN and no outbound reference are not bound to a dock flow: every free door is theirs.
	if want := []string{"WH1-D1", "WH1-D2", "WH1-D3"}; !slices.Equal(got.Ranked[0].EligibleFreeDoors, want) {
		t.Fatalf("eligible doors = %v, want %v", got.Ranked[0].EligibleFreeDoors, want)
	}
	// A door that is closed, one a trailer sits at and one reserved by a move are not free.
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c", views.Closure{ID: "clo-1", SiteID: "WH1", DoorCode: "WH1-D1", From: e.Store.Now().Add(-time.Hour), To: e.Store.Now().Add(time.Hour)}))
	request(t, e, a.TrailerID, door("WH1-D3"), 0, time.Time{})
	got, err = e.Yard.RecommendNextDoor(e.Ctx, "WH1")
	must(t, err)
	if want := []string{"WH1-D2"}; !slices.Equal(doorCodes(got), want) {
		t.Fatalf("free doors = %v, want %v (D1 closed, D3 reserved)", doorCodes(got), want)
	}
	for _, r := range got.Ranked {
		if want := []string{"WH1-D2"}; !slices.Equal(r.EligibleFreeDoors, want) {
			t.Fatalf("row %s eligible doors = %v, want %v", r.TrailerID, r.EligibleFreeDoors, want)
		}
	}
}

func TestRecommendNextDoorHonoursTheDockFlowOfTheDoors(t *testing.T) {
	e := yardEnv()
	declare(t, e, func(in *policyInput) { in.FreeTimeMinutes = 120 })
	arrived(t, e, secondUnit("PLATE1", "T1"), func(in *usecases.CheckInInput) { in.Purpose = "LIVE_LOAD" })
	got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
	must(t, err)
	// An outbound trailer may not take the Inbound door D3.
	if want := []string{"WH1-D1", "WH1-D2"}; !slices.Equal(got.Ranked[0].EligibleFreeDoors, want) {
		t.Fatalf("eligible doors = %v, want %v", got.Ranked[0].EligibleFreeDoors, want)
	}
	// Every door is free: the flow limits what a trailer may take, not which doors are free.
	if want := []string{"WH1-D1", "WH1-D2", "WH1-D3"}; !slices.Equal(doorCodes(got), want) {
		t.Fatalf("free doors = %v, want %v", doorCodes(got), want)
	}
}

func TestRecommendNextDoorExcludesHeldTrailersAndTrailersWithAMove(t *testing.T) {
	e, a, b, c := threeWaiting(t)
	_, err := e.Yard.PlaceHold(e.Ctx, a.TrailerID, trailer.HoldDamaged)
	must(t, err)
	request(t, e, b.TrailerID, door("WH1-D1"), 0, time.Time{})
	got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
	must(t, err)
	if want := []string{c.TrailerID}; !slices.Equal(rankedIDs(got), want) {
		t.Fatalf("ranked = %v, want %v", rankedIDs(got), want)
	}
	byID := map[string]views.NextDoorExcluded{}
	for _, x := range got.Excluded {
		byID[x.TrailerID] = x
	}
	if x := byID[a.TrailerID]; x.ReasonCode != "ON_HOLD" || x.Detail != "DAMAGED" || x.UnitNumber != "T1" {
		t.Errorf("held trailer = %+v", x)
	}
	if x := byID[b.TrailerID]; x.ReasonCode != "OPEN_MOVE" {
		t.Errorf("trailer with a move = %+v", x)
	}
}

func TestRecommendNextDoorLeavesDockedTrailersOut(t *testing.T) {
	e := yardEnv()
	declare(t, e, func(in *policyInput) { in.FreeTimeMinutes = 60 })
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, docked := dockedFor(t, e, "appt-1")
	if docked.State != "DOCKED" {
		t.Fatalf("setup: %+v", docked)
	}
	got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
	must(t, err)
	if len(got.Ranked) != 0 || len(got.Excluded) != 0 || got.Ranked == nil || got.Excluded == nil {
		t.Fatalf("a docked trailer is not waiting: %+v", got)
	}
	if want := []string{"WH1-D2", "WH1-D3"}; !slices.Equal(doorCodes(got), want) {
		t.Fatalf("free doors = %v, want %v", doorCodes(got), want)
	}
}

func TestRecommendNextDoorWithoutFreeTimeUsesTheDwellThresholdOrNothing(t *testing.T) {
	t.Run("dwell threshold of the kind", func(t *testing.T) {
		e := yardEnv()
		declare(t, e, func(in *policyInput) { in.DwellThresholdMinutes = map[shared.TrailerKind]int64{shared.KindDryVan: 90} })
		parked(t, e, "PLATE1", "T1")
		e.Store.Advance(100 * time.Minute)
		got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
		must(t, err)
		r := got.Ranked[0]
		if r.Basis != "DWELL_THRESHOLD" || r.ReasonCode != "DWELL_THRESHOLD_REACHED" || *r.RemainingMinutes != -10 {
			t.Fatalf("row = %+v", r)
		}
		if got.Policy.FreeTimeMinutes != nil || !got.Policy.Declared {
			t.Fatalf("policy = %+v, want a declared policy with no free time", got.Policy)
		}
	})
	t.Run("an undeclared site has no clock", func(t *testing.T) {
		e := yardEnv()
		parked(t, e, "PLATE1", "T1")
		e.Store.Advance(100 * time.Minute)
		got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
		must(t, err)
		r := got.Ranked[0]
		if r.Basis != "NONE" || r.ReasonCode != "NO_CLOCK" || r.RemainingMinutes != nil || r.DwellMinutes != 100 {
			t.Fatalf("row = %+v", r)
		}
		if got.Policy.Declared {
			t.Fatalf("policy = %+v", got.Policy)
		}
	})
}

func TestRecommendNextDoorShowsPlacementConstraintsAndPendingInspections(t *testing.T) {
	e := yardEnv()
	declare(t, e, func(in *policyInput) {
		in.FreeTimeMinutes = 120
		in.RequiredInspections = []yardpolicy.InspectionRule{{Gate: shared.GatePreDock, TemplateID: inspection.ReeferPreCool}}
	})
	_, tr := arrived(t, e, secondUnit("PLATE1", "T1"), func(in *usecases.CheckInInput) {
		in.Trailers[0].Kind, in.Trailers[0].RequiresTemperatureControl = "REEFER", true
	})
	got, err := e.Yard.RecommendNextDoor(e.Ctx, "WH1")
	must(t, err)
	r := got.Ranked[0]
	if r.TrailerID != tr.TrailerID || r.Constraint == nil || *r.Constraint != "REEFER" || !r.PreDockInspectionPending {
		t.Fatalf("row = %+v", r)
	}
}

func TestRecommendNextDoorUnknownSite(t *testing.T) {
	_, err := yardEnv().Yard.RecommendNextDoor(yardEnv().Ctx, "NOPE")
	is(t, err, usecases.ErrSiteNotFound)
}

// --- YF-36 -------------------------------------------------------------------

func pickupAt(e *yardtest.Env, minutes int) time.Time {
	return e.Store.Now().Add(time.Duration(minutes) * time.Minute)
}

func stepKinds(p views.PickupPlan) []string {
	out := make([]string, 0, len(p.Steps))
	for _, s := range p.Steps {
		out = append(out, s.Kind)
	}
	return out
}

func TestProposePickupPlanByTrailerSequencesBackwardFromThePickup(t *testing.T) {
	e := yardEnv()
	declare(t, e, nil)
	tr := parked(t, e, "PLATE1", "T1")
	events := len(e.Store.EventNames())
	pickup := pickupAt(e, 120)
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickup})
	must(t, err)
	if got.Escalate || len(got.EscalationReasons) != 0 {
		t.Fatalf("plan escalates: %+v", got)
	}
	if want := []string{"SEAL_CHECK", "MOVE_TO_DOOR"}; !slices.Equal(stepKinds(got), want) {
		t.Fatalf("steps = %v, want %v", stepKinds(got), want)
	}
	checkPickupStepTimes(t, got, pickup)
	checkPickupStepTools(t, got, tr.TrailerID, pickup)
	checkPickupHeader(t, got, tr.TrailerID)
	if after := len(e.Store.EventNames()); after != events {
		t.Fatalf("a plan raised %d events: it must write nothing", after-events)
	}
	if again, err := e.Yard.GetTrailer(e.Ctx, tr.TrailerID); err != nil || again.Version != tr.Version || again.OpenMoveID != nil {
		t.Fatalf("the trailer changed: %+v, %v", again, err)
	}
}

func checkPickupHeader(t *testing.T, got views.PickupPlan, trailerID string) {
	t.Helper()
	if got.DoorCode == nil || *got.DoorCode != "WH1-D1" || got.Trailer == nil || got.Trailer.TrailerID != trailerID || got.Trailer.UnitNumber != "T1" {
		t.Fatalf("plan = %+v", got)
	}
	if got.RequiredMinutes != 10 || got.AvailableMinutes != 120 || got.SlackMinutes != 110 || got.ShortfallMinutes != 0 {
		t.Fatalf("minutes = %+v", got)
	}
	if got.SiteID == nil || *got.SiteID != "WH1" || got.AppointmentID != nil {
		t.Fatalf("header = %+v", got)
	}
}

func checkPickupStepTimes(t *testing.T, got views.PickupPlan, pickup time.Time) {
	t.Helper()
	seal, move := got.Steps[0], got.Steps[1]
	if !seal.StartBy.Equal(pickup.Add(-10*time.Minute)) || !seal.FinishBy.Equal(pickup.Add(-5*time.Minute)) || !move.StartBy.Equal(pickup.Add(-5*time.Minute)) || !move.FinishBy.Equal(pickup) {
		t.Fatalf("times: seal %v..%v move %v..%v", seal.StartBy, seal.FinishBy, move.StartBy, move.FinishBy)
	}
	if move.Tool != "request_move" || move.Authority != "L3" || move.DurationSource != "POLICY_LEASE" || move.Minutes != 5 || seal.DurationSource != "PLANNING_ALLOWANCE" {
		t.Fatalf("move = %+v, seal = %+v", move, seal)
	}
}

func checkPickupStepTools(t *testing.T, got views.PickupPlan, trailerID string, pickup time.Time) {
	t.Helper()
	seal, move := got.Steps[0], got.Steps[1]
	to, _ := move.Arguments["to"].(map[string]any)
	if move.Arguments["trailerId"] != trailerID || move.Arguments["reason"] != "TO_DOOR" || to["kind"] != "DOOR" || to["code"] != "WH1-D1" || move.Arguments["dueBy"] != pickup.UTC().Format(time.RFC3339) {
		t.Fatalf("move arguments = %v", move.Arguments)
	}
	if seal.Tool != "record_seal" || seal.Arguments["trailerId"] != trailerID || seal.Arguments["state"] != "INTACT" {
		t.Fatalf("seal check = %+v", seal)
	}
}

func TestProposePickupPlanFindsTheTrailerOfAnAppointment(t *testing.T) {
	e := yardEnv()
	declare(t, e, nil)
	// An appointment two hours out: the trailer arrives early and rests at the holding spot.
	e.Book(appointment("appt-1", "WH1-D3", e.Store.Now().Add(2*time.Hour)))
	_, tr := arrived(t, e, withAppointment("appt-1"))
	if tr.State != "PARKED" {
		t.Fatalf("setup: trailer %+v", tr)
	}
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{AppointmentID: "appt-1", PickupAt: pickupAt(e, 180)})
	must(t, err)
	if got.Trailer == nil || got.Trailer.TrailerID != tr.TrailerID || got.AppointmentID == nil || *got.AppointmentID != "appt-1" {
		t.Fatalf("plan = %+v", got)
	}
	// The appointment's own door is preferred.
	if got.DoorCode == nil || *got.DoorCode != "WH1-D3" {
		t.Fatalf("door = %v, want the appointment's WH1-D3", got.DoorCode)
	}
}

func TestProposePickupPlanFallsBackFromAnAppointmentDoorTheTrailerCannotTake(t *testing.T) {
	e := yardEnv()
	declare(t, e, nil)
	// D2 is an Outbound door; the trailer is an unload, so it cannot take it.
	e.Book(appointment("appt-1", "WH1-D2", e.Store.Now().Add(2*time.Hour)))
	arrived(t, e, withAppointment("appt-1"))
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{AppointmentID: "appt-1", PickupAt: pickupAt(e, 180)})
	must(t, err)
	if got.DoorCode == nil || *got.DoorCode != "WH1-D1" || got.Escalate {
		t.Fatalf("plan = %+v, want the first eligible door D1", got)
	}
}

func TestProposePickupPlanEscalatesOnAnUnknownAppointment(t *testing.T) {
	e := yardEnv()
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{AppointmentID: "appt-404", PickupAt: pickupAt(e, 60)})
	must(t, err)
	if !got.Escalate || !slices.Equal(got.EscalationReasons, []string{"UNKNOWN_APPOINTMENT"}) || got.Trailer != nil || got.Steps == nil || len(got.Steps) != 0 || got.SiteID != nil {
		t.Fatalf("plan = %+v", got)
	}
}

func TestProposePickupPlanEscalatesWhenNoTrailerCameForTheAppointment(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", e.Store.Now()))
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{AppointmentID: "appt-1", PickupAt: pickupAt(e, 60)})
	must(t, err)
	if !got.Escalate || !slices.Equal(got.EscalationReasons, []string{"NO_TRAILER_FOR_APPOINTMENT"}) || got.Trailer != nil || got.SiteID == nil || *got.SiteID != "WH1" {
		t.Fatalf("plan = %+v", got)
	}
}

func TestProposePickupPlanEscalatesForATrailerThatAlreadyLeft(t *testing.T) {
	e := yardEnv()
	ci, tr := arrived(t, e, secondUnit("PLATE1", "T1"))
	_, err := e.Yard.CheckOutVisit(e.Ctx, ci.Visit.VisitID, []string{tr.TrailerID})
	must(t, err)
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, 60)})
	must(t, err)
	if !got.Escalate || !slices.Equal(got.EscalationReasons, []string{"TRAILER_NOT_ON_SITE"}) || got.Trailer == nil || got.Trailer.State != "DEPARTED" || len(got.Steps) != 0 {
		t.Fatalf("plan = %+v", got)
	}
}

func TestProposePickupPlanEscalatesOnAHeldTrailerAnOpenMoveAndNoDoor(t *testing.T) {
	t.Run("hold", func(t *testing.T) {
		e := yardEnv()
		tr := parked(t, e, "PLATE1", "T1")
		_, err := e.Yard.PlaceHold(e.Ctx, tr.TrailerID, trailer.HoldSecurity)
		must(t, err)
		got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, 120)})
		must(t, err)
		if !got.Escalate || !slices.Equal(got.EscalationReasons, []string{"TRAILER_ON_HOLD"}) || got.Trailer.Hold == nil || *got.Trailer.Hold != "SECURITY" || got.DoorCode != nil {
			t.Fatalf("plan = %+v", got)
		}
	})
	t.Run("open move", func(t *testing.T) {
		e := yardEnv()
		tr := parked(t, e, "PLATE1", "T1")
		request(t, e, tr.TrailerID, spot("WH1-P1"), 0, time.Time{})
		got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, 120)})
		must(t, err)
		if !got.Escalate || !slices.Equal(got.EscalationReasons, []string{"TRAILER_HAS_OPEN_MOVE"}) {
			t.Fatalf("plan = %+v", got)
		}
	})
	t.Run("no door", func(t *testing.T) {
		e := yardEnv()
		tr := parked(t, e, "PLATE1", "T1")
		from, to := e.Store.Now().Add(-time.Hour), e.Store.Now().Add(24*time.Hour)
		for i, d := range []string{"WH1-D1", "WH1-D2", "WH1-D3"} {
			must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-"+d, views.Closure{ID: "clo-" + string(rune('a'+i)), SiteID: "WH1", DoorCode: d, From: from, To: to}))
		}
		got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, 120)})
		must(t, err)
		if !got.Escalate || !slices.Equal(got.EscalationReasons, []string{"NO_DOOR_AVAILABLE"}) || got.DoorCode != nil {
			t.Fatalf("plan = %+v", got)
		}
		// The move step is still listed, without a destination: the person picks one.
		move := got.Steps[len(got.Steps)-1]
		if move.Kind != "MOVE_TO_DOOR" || move.Arguments["to"] != nil {
			t.Fatalf("move step = %+v", move)
		}
	})
}

func TestProposePickupPlanEscalatesWhenNoSequenceFits(t *testing.T) {
	e := yardEnv()
	tr := parked(t, e, "PLATE1", "T1")
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, 4)})
	must(t, err)
	// 10 minutes of steps (seal 5 + move 5) in 4 minutes.
	if !got.Escalate || !slices.Equal(got.EscalationReasons, []string{"INSUFFICIENT_TIME"}) || got.ShortfallMinutes != 6 || got.SlackMinutes != 0 {
		t.Fatalf("plan = %+v", got)
	}
	if len(got.Steps) != 2 || !got.Steps[0].StartBy.Before(e.Store.Now()) {
		t.Fatalf("the steps that do not fit are still listed: %+v", got.Steps)
	}
}

func TestProposePickupPlanAsksForTheInspectionsThePolicyRequires(t *testing.T) {
	e := yardEnv()
	declare(t, e, func(in *policyInput) {
		in.RequiredInspections = []yardpolicy.InspectionRule{
			{Gate: shared.GatePreDeparture, TemplateID: inspection.TractorTrailer17Point},
			{Gate: shared.GatePreDock, TemplateID: inspection.ReeferPreCool},
		}
	})
	tr := parked(t, e, "PLATE1", "T1")
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, 240)})
	must(t, err)
	if want := []string{"INSPECTION", "INSPECTION", "SEAL_CHECK", "MOVE_TO_DOOR"}; !slices.Equal(stepKinds(got), want) {
		t.Fatalf("steps = %v, want %v", stepKinds(got), want)
	}
	first, second := got.Steps[0], got.Steps[1]
	if first.Arguments["gate"] != "PRE_DOCK" || first.Arguments["templateId"] != inspection.ReeferPreCool || first.Tool != "open_inspection" || first.Arguments["trailerId"] != tr.TrailerID || first.Minutes != 15 {
		t.Fatalf("first inspection = %+v", first)
	}
	if second.Arguments["gate"] != "PRE_DEPARTURE" {
		t.Fatalf("second inspection = %+v", second)
	}

	// Once the pre-dock inspection has passed, it is no longer asked for.
	opened, err := e.Yard.OpenInspection(e.Ctx, usecases.OpenInspectionInput{TrailerID: tr.TrailerID, TemplateID: inspection.ReeferPreCool, Gate: shared.GatePreDock})
	must(t, err)
	for _, it := range opened.Items {
		if it.Required {
			_, err := e.Yard.RecordInspectionItem(e.Ctx, opened.InspectionID, it.ItemCode, inspection.ItemRecord{Result: inspection.ResultPass})
			must(t, err)
		}
	}
	done, err := e.Yard.CompleteInspection(e.Ctx, opened.InspectionID, "")
	must(t, err)
	if done.Status != "PASSED" {
		t.Fatalf("setup: inspection %+v", done)
	}
	got, err = e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, 240)})
	must(t, err)
	if want := []string{"INSPECTION", "SEAL_CHECK", "MOVE_TO_DOOR"}; !slices.Equal(stepKinds(got), want) || got.Steps[0].Arguments["gate"] != "PRE_DEPARTURE" {
		t.Fatalf("steps after the pass = %v", stepKinds(got))
	}
}

func TestProposePickupPlanForADockedTrailerNeedsNoMove(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, docked := dockedFor(t, e, "appt-1")
	got, err := e.Yard.ProposePickupPlan(e.Ctx, usecases.PickupPlanInput{TrailerID: docked.TrailerID, PickupAt: pickupAt(e, 60)})
	must(t, err)
	if want := []string{"SEAL_CHECK"}; !slices.Equal(stepKinds(got), want) || got.DoorCode == nil || *got.DoorCode != "WH1-D1" || got.Escalate {
		t.Fatalf("plan = %+v", got)
	}
	if got.Steps[0].Detail == "" {
		t.Fatalf("no detail on the seal check")
	}
}

func TestProposePickupPlanRefusesBadInput(t *testing.T) {
	e := yardEnv()
	tr := parked(t, e, "PLATE1", "T1")
	future := pickupAt(e, 60)
	cases := []struct {
		name string
		in   usecases.PickupPlanInput
		want error
	}{
		{"both references", usecases.PickupPlanInput{TrailerID: tr.TrailerID, AppointmentID: "appt-1", PickupAt: future}, shared.ErrValidation},
		{"neither reference", usecases.PickupPlanInput{PickupAt: future}, shared.ErrValidation},
		{"no pickup time", usecases.PickupPlanInput{TrailerID: tr.TrailerID}, shared.ErrValidation},
		{"pickup now", usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: e.Store.Now()}, shared.ErrValidation},
		{"pickup in the past", usecases.PickupPlanInput{TrailerID: tr.TrailerID, PickupAt: pickupAt(e, -5)}, shared.ErrValidation},
		{"unknown trailer", usecases.PickupPlanInput{TrailerID: "trl-404", PickupAt: future}, usecases.ErrTrailerNotFound},
	}
	for _, tc := range cases {
		if _, err := e.Yard.ProposePickupPlan(e.Ctx, tc.in); !isErr(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

// --- YF-37 -------------------------------------------------------------------

func TestListGateRecordGapsFindsVisitsStillOpenPastThePolicyTime(t *testing.T) {
	e := yardEnv()
	declare(t, e, func(in *policyInput) { in.FreeTimeMinutes = 120 })
	old, _ := arrived(t, e, secondUnit("PLATE1", "T1"))
	e.Store.Advance(100 * time.Minute)
	arrived(t, e, secondUnit("PLATE2", "T2"))
	e.Store.Advance(30 * time.Minute) // PLATE1: 130 minutes, PLATE2: 30
	gone, goneTr := arrived(t, e, secondUnit("PLATE3", "T3"))
	_, err := e.Yard.CheckOutVisit(e.Ctx, gone.Visit.VisitID, []string{goneTr.TrailerID})
	must(t, err)
	events := len(e.Store.EventNames())

	got, err := e.Yard.ListGateRecordGaps(e.Ctx, "WH1")
	must(t, err)
	if len(got.MissingCheckOuts) != 1 {
		t.Fatalf("gaps = %+v", got.MissingCheckOuts)
	}
	checkOldVisitGap(t, got.MissingCheckOuts[0], old)
	if got.SiteID != "WH1" || !got.Policy.Declared || *got.Policy.FreeTimeMinutes != 120 || len(got.UnseenTrailers) != 0 || got.CheckedYardChecks != 0 || got.Truncated {
		t.Fatalf("header = %+v", got)
	}
	if len(got.UnjudgedVisitIDs) != 0 || got.UnjudgedVisitIDs == nil {
		t.Fatalf("unjudged = %v", got.UnjudgedVisitIDs)
	}
	if after := len(e.Store.EventNames()); after != events {
		t.Fatalf("the read raised %d events", after-events)
	}
}

func checkOldVisitGap(t *testing.T, g views.CheckOutGap, old views.CheckIn) {
	t.Helper()
	if g.VisitID != old.Visit.VisitID || g.MinutesOnSite != 130 || g.LimitMinutes != 120 || g.OverMinutes != 10 || g.LimitSource != "FREE_TIME" || g.Code != "CHECKOUT_MISSING_PAST_POLICY_TIME" {
		t.Fatalf("gap = %+v", g)
	}
	if !g.ArrivedAt.Equal(yardtest.T0) || !slices.Equal(g.TrailerIDs, []string{old.Trailers[0].TrailerID}) {
		t.Fatalf("evidence = %+v", g)
	}
}

func TestListGateRecordGapsNamesTheVisitsItCannotJudge(t *testing.T) {
	e := yardEnv()
	ci, _ := arrived(t, e, secondUnit("PLATE1", "T1"))
	e.Store.Advance(1000 * time.Hour)
	got, err := e.Yard.ListGateRecordGaps(e.Ctx, "WH1")
	must(t, err)
	if len(got.MissingCheckOuts) != 0 || !slices.Equal(got.UnjudgedVisitIDs, []string{ci.Visit.VisitID}) || got.Policy.Declared {
		t.Fatalf("answer = %+v: with no free time and no threshold the visit is unjudged, not clean", got)
	}
}

func TestListGateRecordGapsUsesTheDwellThresholdWithoutFreeTime(t *testing.T) {
	e := yardEnv()
	declare(t, e, func(in *policyInput) { in.DwellThresholdMinutes = map[shared.TrailerKind]int64{shared.KindDryVan: 60} })
	arrived(t, e, secondUnit("PLATE1", "T1"))
	e.Store.Advance(90 * time.Minute)
	got, err := e.Yard.ListGateRecordGaps(e.Ctx, "WH1")
	must(t, err)
	if len(got.MissingCheckOuts) != 1 || got.MissingCheckOuts[0].LimitSource != "DWELL_THRESHOLD" || got.MissingCheckOuts[0].LimitMinutes != 60 || got.MissingCheckOuts[0].OverMinutes != 30 {
		t.Fatalf("gaps = %+v", got.MissingCheckOuts)
	}
}

func TestListGateRecordGapsFindsUnitsSeenByAYardCheckButAbsentFromTheBoard(t *testing.T) {
	e := yardEnv()
	parked(t, e, "PLATE1", "T1")
	check, err := e.Yard.OpenYardCheck(e.Ctx, "WH1")
	must(t, err)
	for _, o := range [][2]string{{"WH1-H1", "T1"}, {"WH1-P1", "ROGUE"}, {"WH1-P2", "LATE"}} {
		_, err = e.Yard.RecordObservation(e.Ctx, check.YardCheckID, o[0], o[1])
		must(t, err)
	}
	e.Store.Advance(10 * time.Minute)
	closed, err := e.Yard.CloseYardCheck(e.Ctx, check.YardCheckID)
	must(t, err)

	got, err := e.Yard.ListGateRecordGaps(e.Ctx, "WH1")
	must(t, err)
	if got.CheckedYardChecks != 1 || len(got.UnseenTrailers) != 2 {
		t.Fatalf("answer = %+v", got)
	}
	u := got.UnseenTrailers[0]
	if u.UnitNumber != "LATE" || u.YardCheckID != check.YardCheckID || u.LocationCode != "WH1-P2" || !u.SeenAt.Equal(*closed.ClosedAt) || u.Code != "SEEN_BY_YARD_CHECK_ABSENT_FROM_BOARD" {
		t.Fatalf("first unseen = %+v", u)
	}
	if got.UnseenTrailers[1].UnitNumber != "ROGUE" {
		t.Fatalf("second unseen = %+v", got.UnseenTrailers[1])
	}

	// The board catches up: LATE checks in, so it is no longer absent.
	arrived(t, e, secondUnit("PLATE9", "LATE"))
	got, err = e.Yard.ListGateRecordGaps(e.Ctx, "WH1")
	must(t, err)
	if len(got.UnseenTrailers) != 1 || got.UnseenTrailers[0].UnitNumber != "ROGUE" {
		t.Fatalf("unseen = %+v, want only ROGUE", got.UnseenTrailers)
	}
}

func TestListGateRecordGapsReadsOnlyTheLatestYardChecks(t *testing.T) {
	e := yardEnv()
	for i := 0; i < 7; i++ {
		check, err := e.Yard.OpenYardCheck(e.Ctx, "WH1")
		must(t, err)
		_, err = e.Yard.RecordObservation(e.Ctx, check.YardCheckID, "WH1-P1", "ROGUE-"+string(rune('0'+i)))
		must(t, err)
		e.Store.Advance(time.Minute)
		_, err = e.Yard.CloseYardCheck(e.Ctx, check.YardCheckID)
		must(t, err)
	}
	got, err := e.Yard.ListGateRecordGaps(e.Ctx, "WH1")
	must(t, err)
	if got.CheckedYardChecks != usecases.GapYardCheckLookback || len(got.UnseenTrailers) != usecases.GapYardCheckLookback {
		t.Fatalf("checked %d, unseen %d, want %d", got.CheckedYardChecks, len(got.UnseenTrailers), usecases.GapYardCheckLookback)
	}
	if got.UnseenTrailers[0].UnitNumber != "ROGUE-6" {
		t.Fatalf("newest first: %+v", got.UnseenTrailers[0])
	}
}

func TestListGateRecordGapsUnknownSite(t *testing.T) {
	e := yardEnv()
	_, err := e.Yard.ListGateRecordGaps(e.Ctx, "NOPE")
	is(t, err, usecases.ErrSiteNotFound)
}

// --- YF-38 -------------------------------------------------------------------

func TestCheckTimeOnSiteOfAVisitStillOnSite(t *testing.T) {
	e := yardEnv()
	ci, _ := arrived(t, e, secondUnit("PLATE1", "T1"))
	e.Store.Advance(95 * time.Minute)
	claimed := int64(120)
	got, err := e.Yard.CheckTimeOnSite(e.Ctx, ci.Visit.VisitID, &claimed)
	must(t, err)
	if got.Status != "ON_SITE" || got.RecordedMinutes != 95 || got.GateOut != nil || !got.GateIn.Equal(yardtest.T0) || !got.AsOf.Equal(e.Store.Now()) || got.SiteID != "WH1" {
		t.Fatalf("answer = %+v", got)
	}
	if got.ClaimedMinutes == nil || *got.ClaimedMinutes != 120 || *got.DifferenceMinutes != 25 || *got.Verdict != "EXCEEDS_RECORD" {
		t.Fatalf("claim = %+v", got)
	}
	if len(got.Events) != 1 || got.Events[0].Event != "VisitCheckedIn" || !got.Events[0].At.Equal(yardtest.T0) {
		t.Fatalf("events = %+v", got.Events)
	}
}

func TestCheckTimeOnSiteOfACheckedOutVisit(t *testing.T) {
	e := yardEnv()
	ci, tr := arrived(t, e, secondUnit("PLATE1", "T1"))
	e.Store.Advance(80 * time.Minute)
	_, err := e.Yard.CheckOutVisit(e.Ctx, ci.Visit.VisitID, []string{tr.TrailerID})
	must(t, err)
	e.Store.Advance(500 * time.Minute) // the figure stops at the gate-out
	got, err := e.Yard.CheckTimeOnSite(e.Ctx, ci.Visit.VisitID, nil)
	must(t, err)
	if got.Status != "CHECKED_OUT" || got.RecordedMinutes != 80 || got.GateOut == nil || !got.GateOut.Equal(yardtest.T0.Add(80*time.Minute)) {
		t.Fatalf("answer = %+v", got)
	}
	if got.ClaimedMinutes != nil || got.DifferenceMinutes != nil || got.Verdict != nil {
		t.Fatalf("no claim was given but the answer has one: %+v", got)
	}
	if len(got.Events) != 2 || got.Events[0].Event != "VisitCheckedIn" || got.Events[1].Event != "VisitCheckedOut" || !got.Events[1].At.Equal(*got.GateOut) {
		t.Fatalf("events = %+v", got.Events)
	}
}

func TestCheckTimeOnSiteOfARejectedVisit(t *testing.T) {
	e := yardEnv()
	declare(t, e, func(in *policyInput) { in.SealMismatchAction = yardpolicy.Reject })
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	ci := checkIn(t, e, withAppointment("appt-1"), func(in *usecases.CheckInInput) { in.Trailers[0].SealNumber = "SL-9" })
	if ci.Visit.State != "REJECTED" {
		t.Fatalf("setup: %+v", ci.Visit)
	}
	e.Store.Advance(time.Hour)
	got, err := e.Yard.CheckTimeOnSite(e.Ctx, ci.Visit.VisitID, nil)
	must(t, err)
	if got.Status != "REJECTED" || got.RecordedMinutes != 0 || got.GateOut != nil || len(got.Events) != 1 || got.Events[0].Event != "VisitRejected" {
		t.Fatalf("answer = %+v", got)
	}
}

func TestCheckTimeOnSiteRefusals(t *testing.T) {
	e := yardEnv()
	ci, _ := arrived(t, e, secondUnit("PLATE1", "T1"))
	_, err := e.Yard.CheckTimeOnSite(e.Ctx, "visit-404", nil)
	is(t, err, usecases.ErrVisitNotFound)
	neg := int64(-5)
	_, err = e.Yard.CheckTimeOnSite(e.Ctx, ci.Visit.VisitID, &neg)
	is(t, err, shared.ErrValidation)
}
