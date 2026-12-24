package yardplan_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
)

func kinds(needs []yardplan.Need) []yardplan.StepKind {
	out := make([]yardplan.StepKind, 0, len(needs))
	for _, n := range needs {
		out = append(out, n.Kind)
	}
	return out
}

func TestPlanNeedsSequenceIsInspectionsThenSealCheckThenMove(t *testing.T) {
	got := yardplan.PlanNeeds(yardplan.TrailerFacts{
		Loaded: true, LeaseSeconds: 300,
		Pending: []yardplan.PendingInspection{
			{Gate: shared.GatePreDeparture, TemplateID: "b"},
			{Gate: shared.GatePreDock, TemplateID: "z"},
			{Gate: shared.GatePreDock, TemplateID: "a"},
			{Gate: shared.GatePreLoad, TemplateID: "m"},
		},
	})
	want := []yardplan.StepKind{yardplan.StepInspection, yardplan.StepInspection, yardplan.StepInspection, yardplan.StepInspection, yardplan.StepSealCheck, yardplan.StepMoveToDoor}
	if !slices.Equal(kinds(got), want) {
		t.Fatalf("kinds = %v, want %v", kinds(got), want)
	}
	// Inspections are ordered by gate (dock, load, departure), then template id.
	type gt struct {
		g shared.Gate
		t string
	}
	var order []gt
	for _, n := range got[:4] {
		order = append(order, gt{n.Gate, n.TemplateID})
	}
	wantOrder := []gt{{shared.GatePreDock, "a"}, {shared.GatePreDock, "z"}, {shared.GatePreLoad, "m"}, {shared.GatePreDeparture, "b"}}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("inspection order = %v, want %v", order, wantOrder)
	}
}

func TestPlanNeedsDurations(t *testing.T) {
	got := yardplan.PlanNeeds(yardplan.TrailerFacts{Loaded: true, LeaseSeconds: 300, Pending: []yardplan.PendingInspection{{Gate: shared.GatePreDock, TemplateID: "a"}}})
	if got[0].Minutes != yardplan.InspectionAllowanceMinutes || got[0].Source != yardplan.SourcePlanningAllowance {
		t.Errorf("inspection = %+v", got[0])
	}
	if got[1].Minutes != yardplan.SealCheckAllowanceMinutes || got[1].Source != yardplan.SourcePlanningAllowance {
		t.Errorf("seal check = %+v", got[1])
	}
	if got[2].Minutes != 5 || got[2].Source != yardplan.SourcePolicyLease {
		t.Errorf("move = %+v, want the 300 s lease as 5 minutes", got[2])
	}
}

func TestPlanNeedsMoveMinutesRoundTheLeaseUp(t *testing.T) {
	for _, tc := range []struct{ lease, want int }{{300, 5}, {301, 6}, {60, 1}, {59, 1}, {1, 1}, {0, 1}, {-30, 1}, {600, 10}, {659, 11}} {
		got := yardplan.PlanNeeds(yardplan.TrailerFacts{LeaseSeconds: tc.lease})
		if len(got) != 1 || got[0].Kind != yardplan.StepMoveToDoor || got[0].Minutes != tc.want {
			t.Errorf("lease %d s: %+v, want a %d minute move", tc.lease, got, tc.want)
		}
	}
}

func TestPlanNeedsOmitsWhatIsAlreadyDone(t *testing.T) {
	t.Run("a docked trailer needs no move and no dock inspection", func(t *testing.T) {
		got := yardplan.PlanNeeds(yardplan.TrailerFacts{
			Docked: true, Loaded: true, SealRecorded: true, LeaseSeconds: 300,
			Pending: []yardplan.PendingInspection{{Gate: shared.GatePreDock, TemplateID: "a"}, {Gate: shared.GatePreDeparture, TemplateID: "b"}},
		})
		if want := []yardplan.StepKind{yardplan.StepInspection, yardplan.StepSealCheck}; !slices.Equal(kinds(got), want) {
			t.Fatalf("kinds = %v, want %v", kinds(got), want)
		}
		if got[0].Gate != shared.GatePreDeparture {
			t.Errorf("remaining inspection is %s, want the departure one", got[0].Gate)
		}
	})
	t.Run("an empty trailer has no seal to check", func(t *testing.T) {
		got := yardplan.PlanNeeds(yardplan.TrailerFacts{Loaded: false, LeaseSeconds: 300})
		if want := []yardplan.StepKind{yardplan.StepMoveToDoor}; !slices.Equal(kinds(got), want) {
			t.Fatalf("kinds = %v", kinds(got))
		}
	})
	t.Run("nothing to do is an empty, non-nil list", func(t *testing.T) {
		got := yardplan.PlanNeeds(yardplan.TrailerFacts{Docked: true})
		if got == nil || len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
}

func TestPlanNeedsSealCheckSaysWhatToDo(t *testing.T) {
	missing := yardplan.PlanNeeds(yardplan.TrailerFacts{Loaded: true, Docked: true})[0]
	recorded := yardplan.PlanNeeds(yardplan.TrailerFacts{Loaded: true, Docked: true, SealRecorded: true})[0]
	if missing.SealRecorded || !recorded.SealRecorded || missing.Detail == recorded.Detail || missing.Detail == "" || recorded.Detail == "" {
		t.Fatalf("missing = %+v, recorded = %+v", missing, recorded)
	}
}

func TestBuildPickupPlanSequencesBackwardFromThePickup(t *testing.T) {
	needs := yardplan.PlanNeeds(yardplan.TrailerFacts{
		Loaded: true, LeaseSeconds: 300,
		Pending: []yardplan.PendingInspection{{Gate: shared.GatePreDock, TemplateID: "a"}},
	}) // 15 + 5 + 5 minutes
	pickup := t0.Add(120 * time.Minute)
	got := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: t0, PickupAt: pickup, Needs: needs})
	if got.Escalate || len(got.Reasons) != 0 {
		t.Fatalf("plan escalates: %+v", got)
	}
	want := []struct {
		kind          yardplan.StepKind
		start, finish int
	}{{yardplan.StepInspection, 95, 110}, {yardplan.StepSealCheck, 110, 115}, {yardplan.StepMoveToDoor, 115, 120}}
	if len(got.Steps) != len(want) {
		t.Fatalf("steps = %+v", got.Steps)
	}
	for i, w := range want {
		s := got.Steps[i]
		if s.Sequence != i+1 || s.Kind != w.kind || !s.StartBy.Equal(t0.Add(time.Duration(w.start)*time.Minute)) || !s.FinishBy.Equal(t0.Add(time.Duration(w.finish)*time.Minute)) {
			t.Errorf("step %d = %+v, want %s %d..%d", i, s, w.kind, w.start, w.finish)
		}
	}
	if got.RequiredMinutes != 25 || got.AvailableMinutes != 120 || got.SlackMinutes != 95 || got.ShortfallMinutes != 0 {
		t.Errorf("minutes = required %d available %d slack %d shortfall %d", got.RequiredMinutes, got.AvailableMinutes, got.SlackMinutes, got.ShortfallMinutes)
	}
}

func TestBuildPickupPlanFitsExactlyAtTheEdge(t *testing.T) {
	needs := yardplan.PlanNeeds(yardplan.TrailerFacts{LeaseSeconds: 300}) // one 5 minute move
	got := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: t0, PickupAt: t0.Add(5 * time.Minute), Needs: needs})
	if got.Escalate || got.SlackMinutes != 0 || !got.Steps[0].StartBy.Equal(t0) {
		t.Fatalf("an exact fit must not escalate: %+v", got)
	}
}

func TestBuildPickupPlanEscalatesWhenNoSequenceFits(t *testing.T) {
	needs := yardplan.PlanNeeds(yardplan.TrailerFacts{LeaseSeconds: 300}) // 5 minutes
	got := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: t0, PickupAt: t0.Add(4 * time.Minute), Needs: needs})
	if !got.Escalate || !slices.Equal(got.Reasons, []yardplan.Blocker{yardplan.BlockerInsufficientTime}) {
		t.Fatalf("plan = %+v", got)
	}
	if got.ShortfallMinutes != 1 || got.SlackMinutes != 0 || got.AvailableMinutes != 4 {
		t.Errorf("shortfall %d slack %d available %d", got.ShortfallMinutes, got.SlackMinutes, got.AvailableMinutes)
	}
	// The steps are still listed so the human sees what would not fit; the first starts in the past.
	if len(got.Steps) != 1 || !got.Steps[0].StartBy.Before(t0) {
		t.Errorf("steps = %+v", got.Steps)
	}
}

func TestBuildPickupPlanShortfallRoundsUp(t *testing.T) {
	needs := yardplan.PlanNeeds(yardplan.TrailerFacts{LeaseSeconds: 300})
	got := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: t0.Add(30 * time.Second), PickupAt: t0.Add(5 * time.Minute), Needs: needs})
	if !got.Escalate || got.ShortfallMinutes != 1 {
		t.Fatalf("plan = %+v, want a 1 minute shortfall (30 s late, rounded up)", got)
	}
}

func TestBuildPickupPlanCarriesBlockersAndAddsTimeLast(t *testing.T) {
	needs := yardplan.PlanNeeds(yardplan.TrailerFacts{LeaseSeconds: 300})
	got := yardplan.BuildPickupPlan(yardplan.PlanInput{
		Now: t0, PickupAt: t0.Add(time.Minute), Needs: needs,
		Blockers: []yardplan.Blocker{yardplan.BlockerTrailerOnHold, yardplan.BlockerNoDoorAvailable, yardplan.BlockerTrailerOnHold},
	})
	want := []yardplan.Blocker{yardplan.BlockerNoDoorAvailable, yardplan.BlockerTrailerOnHold, yardplan.BlockerInsufficientTime}
	if !got.Escalate || !slices.Equal(got.Reasons, want) {
		t.Fatalf("reasons = %v, want %v (sorted, once each, the time reason last)", got.Reasons, want)
	}
}

func TestBuildPickupPlanBlockerAloneEscalatesEvenWhenItFits(t *testing.T) {
	got := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: t0, PickupAt: t0.Add(time.Hour), Blockers: []yardplan.Blocker{yardplan.BlockerNoTrailerForAppointment}})
	if !got.Escalate || len(got.Steps) != 0 || got.SlackMinutes != 60 {
		t.Fatalf("plan = %+v", got)
	}
}

func TestBuildPickupPlanNoStepsNoBlockersIsAnEmptyPlan(t *testing.T) {
	got := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: t0, PickupAt: t0.Add(time.Hour)})
	if got.Escalate || got.Steps == nil || len(got.Steps) != 0 || got.Reasons == nil || len(got.Reasons) != 0 || got.RequiredMinutes != 0 {
		t.Fatalf("plan = %+v", got)
	}
}

// Property: for any needs and any pickup, the steps tile the time before the
// pickup with no gap and no overlap, end exactly at the pickup, the first starts
// at pickup minus the required minutes, and escalate is true exactly when that
// start is before now.
func TestBuildPickupPlanTilingProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 17))
	for round := 0; round < 300; round++ {
		f := yardplan.TrailerFacts{Loaded: rng.IntN(2) == 0, Docked: rng.IntN(3) == 0, LeaseSeconds: rng.IntN(900)}
		for i := 0; i < rng.IntN(4); i++ {
			f.Pending = append(f.Pending, yardplan.PendingInspection{Gate: shared.GatePreDeparture, TemplateID: string(rune('a' + i))})
		}
		needs := yardplan.PlanNeeds(f)
		lead := time.Duration(rng.IntN(90)) * time.Minute
		pickup := t0.Add(lead)
		checkTiling(t, round, needs, yardplan.BuildPickupPlan(yardplan.PlanInput{Now: t0, PickupAt: pickup, Needs: needs}), pickup, lead)
	}
}

func checkTiling(t *testing.T, round int, needs []yardplan.Need, got yardplan.Plan, pickup time.Time, lead time.Duration) {
	t.Helper()
	total := 0
	for _, n := range needs {
		total += n.Minutes
	}
	if got.RequiredMinutes != int64(total) || len(got.Steps) != len(needs) {
		t.Fatalf("round %d: required %d steps %d, want %d and %d", round, got.RequiredMinutes, len(got.Steps), total, len(needs))
	}
	cursor := pickup.Add(-time.Duration(total) * time.Minute)
	for i, s := range got.Steps {
		if !s.StartBy.Equal(cursor) || !s.FinishBy.Equal(cursor.Add(time.Duration(s.Minutes)*time.Minute)) || s.Kind != needs[i].Kind {
			t.Fatalf("round %d step %d does not tile: %+v at cursor %v", round, i, s, cursor)
		}
		cursor = s.FinishBy
	}
	if !cursor.Equal(pickup) {
		t.Fatalf("round %d: last step ends %v, pickup %v", round, cursor, pickup)
	}
	wantEscalate := pickup.Add(-time.Duration(total) * time.Minute).Before(t0)
	if got.Escalate != wantEscalate {
		t.Fatalf("round %d: escalate = %v, want %v (lead %v, required %d)", round, got.Escalate, wantEscalate, lead, total)
	}
	if (got.ShortfallMinutes > 0) != wantEscalate || (got.ShortfallMinutes > 0 && got.SlackMinutes != 0) {
		t.Fatalf("round %d: shortfall/slack inconsistent: %+v", round, got)
	}
}
