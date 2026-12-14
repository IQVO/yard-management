package usecases_test

import (
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

// displacements returns the pending TrailerDisplacementUnresolved and
// relocation YardMoveRequested events after since.
func eventsNamed(e *yardtest.Env, name string) []shared.Event {
	out := []shared.Event{}
	for _, ev := range e.Store.Events() {
		if ev.EventName() == name {
			out = append(out, ev)
		}
	}
	return out
}

func closure(id, doorCode string, from time.Time) views.Closure {
	return views.Closure{ID: id, SiteID: "WH1", DoorCode: doorCode, From: from, To: from.Add(4 * time.Hour)}
}

func openMoveOf(t *testing.T, e *yardtest.Env, trailerID string) views.Move {
	t.Helper()
	mv, err := e.Store.Moves().FindOpenByTrailer(e.Ctx, trailerID)
	if err != nil {
		t.Fatalf("no open move for %s: %v", trailerID, err)
	}
	return views.Move{MoveID: mv.ID(), Reason: string(mv.Reason()), To: mv.To()}
}

func TestAnEffectiveClosureRelocatesTheDockedTrailer(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", e.Store.Now())))
	mv := openMoveOf(t, e, tr.TrailerID)
	if mv.Reason != "FROM_DOOR" || mv.To.Kind != shared.Spot {
		t.Fatalf("relocation %+v", mv)
	}
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c2", closure("clo-1", "WH1-D1", e.Store.Now())))
	if n := len(eventsNamed(e, "YardMoveRequested")); n != 2 { // check-in move + one relocation
		t.Fatalf("a repeat requests no second move: %d", n)
	}
}

func TestAFutureClosureWaitsForTheSweepAtItsExactStart(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	start := e.Store.Now().Add(time.Hour)
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", start)))
	if _, err := e.Store.Moves().FindOpenByTrailer(e.Ctx, tr.TrailerID); err == nil {
		t.Fatal("a future closure moves nothing yet")
	}
	e.Store.SetNow(start.Add(-time.Nanosecond))
	sw, err := e.Yard.SweepDoorClosures(e.Ctx)
	must(t, err)
	if sw.Count != 0 {
		t.Fatalf("just before the start: %+v", sw)
	}
	e.Store.SetNow(start)
	sw, err = e.Yard.SweepDoorClosures(e.Ctx)
	must(t, err)
	if sw.Count != 1 || openMoveOf(t, e, tr.TrailerID).Reason != "FROM_DOOR" {
		t.Fatalf("at the start: %+v", sw)
	}
	e.Store.SetNow(start.Add(time.Nanosecond))
	if sw, _ = e.Yard.SweepDoorClosures(e.Ctx); sw.Count != 0 {
		t.Fatalf("a second pass changes nothing: %+v", sw)
	}
}

func TestALiftedOrEndedClosureRelocatesNothing(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	past := closure("clo-old", "WH1-D1", e.Store.Now().Add(-5*time.Hour))
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c0", past))
	must(t, e.Yard.LiftClosure(e.Ctx, "ev-l1", "clo-1"))
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", e.Store.Now())))
	if sw, err := e.Yard.SweepDoorClosures(e.Ctx); err != nil || sw.Count != 0 {
		t.Fatalf("sweep %+v %v", sw, err)
	}
	if _, err := e.Store.Moves().FindOpenByTrailer(e.Ctx, tr.TrailerID); err == nil {
		t.Fatal("nothing moves")
	}
}

func TestDoorWorkInProgressUnderAClosureIsFlaggedNotMoved(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	_, err := e.Yard.StartDoorWork(e.Ctx, tr.TrailerID)
	must(t, err)
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", e.Store.Now())))
	if _, err := e.Store.Moves().FindOpenByTrailer(e.Ctx, tr.TrailerID); err == nil {
		t.Fatal("a trailer mid-unload is not moved")
	}
	flags := eventsNamed(e, "TrailerDisplacementUnresolved")
	if len(flags) != 1 {
		t.Fatalf("flags %d", len(flags))
	}
	f := flags[0].(trailer.TrailerDisplacementUnresolved)
	if f.Reason != trailer.DoorClosed || f.LocationCode != "WH1-D1" || f.DoorWork == nil || *f.DoorWork != "IN_PROGRESS" {
		t.Fatalf("flag %+v", f)
	}
	if sw, _ := e.Yard.SweepDoorClosures(e.Ctx); sw.Count != 0 || len(eventsNamed(e, "TrailerDisplacementUnresolved")) != 1 {
		t.Fatalf("the sweep does not flag it twice: %+v", sw)
	}
}

func TestARetiredSpotRelocatesItsParkedTrailer(t *testing.T) {
	e := yardEnv()
	_, tr := arrived(t, e)
	from := tr.Location.Code
	must(t, e.Yard.DecommissionSlot(e.Ctx, "ev-d1", from))
	mv := openMoveOf(t, e, tr.TrailerID)
	if mv.Reason != "RELOCATE" || mv.To.Kind != shared.Spot || mv.To.Code == from {
		t.Fatalf("relocation %+v from %s", mv, from)
	}
	must(t, e.Yard.DecommissionSlot(e.Ctx, "ev-d2", from))
	if n := len(eventsNamed(e, "YardMoveRequested")); n != 2 {
		t.Fatalf("a repeat requests no second move: %d", n)
	}
}

func TestARetiredDoorWithNoFreeSpotFlagsItsTrailer(t *testing.T) {
	e := yardtest.New()
	e.Site("WH1", []string{"WH1-P1"}, map[string]string{"WH1-D1": "Both"})
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, docked := dockedFor(t, e, "appt-1")
	_, parked := arrived(t, e, func(in *usecases.CheckInInput) { in.Trailers[0].UnitNumber, in.TractorPlate = "T2", "PLATE2" })
	if parked.Location.Code != "WH1-P1" {
		t.Fatalf("setup: the only spot is taken by %+v", parked)
	}
	must(t, e.Yard.DecommissionSlot(e.Ctx, "ev-d1", "WH1-D1"))
	flags := eventsNamed(e, "TrailerDisplacementUnresolved")
	if len(flags) != 1 {
		t.Fatalf("flags %d", len(flags))
	}
	if f := flags[0].(trailer.TrailerDisplacementUnresolved); f.TrailerID != docked.TrailerID || f.Reason != trailer.SlotRetired || f.LocationKind != shared.Door {
		t.Fatalf("flag %+v", f)
	}
}

func TestAnEmptySlotOrDoorRetiresQuietly(t *testing.T) {
	e := yardEnv()
	must(t, e.Yard.DecommissionSlot(e.Ctx, "ev-d1", "WH1-P2"))
	must(t, e.Yard.DecommissionSlot(e.Ctx, "ev-d2", "UNKNOWN"))
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D2", e.Store.Now())))
	if len(e.Store.Events()) != 0 {
		t.Fatalf("events %+v", e.Store.Events())
	}
}

func TestAStillSecuredTrailerUnderAClosureIsFlaggedNotMoved(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	_, err := e.Yard.SecureTrailer(e.Ctx, tr.TrailerID, "RESTRAINT", "op-1")
	must(t, err)
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", e.Store.Now())))
	if _, err := e.Store.Moves().FindOpenByTrailer(e.Ctx, tr.TrailerID); err == nil {
		t.Fatal("a trailer still secured at the door is not moved")
	}
	if n := len(eventsNamed(e, "TrailerDisplacementUnresolved")); n != 1 {
		t.Fatalf("flags %d, want 1", n)
	}
}

func TestAFlagOnARetiredSpotIsRetriedWhenASpotFrees(t *testing.T) {
	e := yardtest.New()
	e.Site("WH1", []string{"WH1-P1", "WH1-P2"}, map[string]string{"WH1-D1": "Both"})
	_, a := arrived(t, e)
	_, b := arrived(t, e, func(in *usecases.CheckInInput) { in.Trailers[0].UnitNumber, in.TractorPlate = "T2", "PLATE2" })
	must(t, e.Yard.DecommissionSlot(e.Ctx, "ev-d1", a.Location.Code))
	if n := len(eventsNamed(e, "TrailerDisplacementUnresolved")); n != 1 {
		t.Fatalf("setup: flags %d", n)
	}
	if sw, err := e.Yard.SweepDoorClosures(e.Ctx); err != nil || sw.Count != 0 {
		t.Fatalf("still no free spot: %+v %v", sw, err)
	}
	mv, err := e.Yard.RequestMove(e.Ctx, usecases.RequestMoveInput{TrailerID: b.TrailerID, To: shared.Location{Kind: shared.Door, Code: "WH1-D1"}})
	must(t, err)
	_, err = e.Yard.ClaimNextMove(e.Ctx, "WH1", "hst-1")
	must(t, err)
	_, err = e.Yard.CompleteMove(e.Ctx, usecases.CompleteMoveInput{MoveID: mv.MoveID, HostlerRef: "hst-1"})
	must(t, err)
	e.Store.SetNow(e.Store.Now().Add(time.Hour))
	sw, err := e.Yard.SweepDoorClosures(e.Ctx)
	must(t, err)
	if _, err := e.Store.Moves().FindOpenByTrailer(e.Ctx, a.TrailerID); err != nil || sw.Count != 1 {
		t.Fatalf("the trailer flagged on retired spot %s is relocated once %s frees: %+v %v", a.Location.Code, b.Location.Code, sw, err)
	}
	if n := len(eventsNamed(e, "TrailerDisplacementUnresolved")); n != 1 {
		t.Fatalf("no second flag: %d", n)
	}
}
