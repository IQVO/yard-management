package usecases_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

// refusingMoves is a MoveRepo whose Save refuses every move, as the domain
// refuses a row it cannot store.
type refusingMoves struct{ ports.MoveRepo }

func (refusingMoves) Save(context.Context, *yardmove.Move) error {
	return shared.Invalid("the relocation move is refused")
}

func refusingYard(e *yardtest.Env) *usecases.Yard {
	deps := yardtest.Deps(e.Store)
	deps.Moves = refusingMoves{deps.Moves}
	return usecases.New(deps)
}

func flagsOf(e *yardtest.Env) []trailer.TrailerDisplacementUnresolved {
	out := []trailer.TrailerDisplacementUnresolved{}
	for _, ev := range eventsNamed(e, "TrailerDisplacementUnresolved") {
		out = append(out, ev.(trailer.TrailerDisplacementUnresolved))
	}
	return out
}

func TestARefusedRelocationOnARetiredSlotFlagsTheTrailerAndTheSweepLaterMovesIt(t *testing.T) {
	e := yardEnv()
	_, tr := arrived(t, e)
	from := tr.Location.Code
	must(t, refusingYard(e).DecommissionSlot(e.Ctx, "ev-d1", from))
	flags := flagsOf(e)
	if len(flags) != 1 || flags[0].TrailerID != tr.TrailerID || flags[0].Reason != trailer.SlotRetired || flags[0].LocationCode != from {
		t.Fatalf("the trailer whose relocation was refused is flagged SLOT_RETIRED at %s: %+v", from, flags)
	}
	must(t, refusingYard(e).DecommissionSlot(e.Ctx, "ev-d2", from))
	if n := len(flagsOf(e)); n != 1 {
		t.Fatalf("once per stay: %d flags", n)
	}
	e.Store.SetNow(e.Store.Now().Add(time.Minute))
	sw, err := e.Yard.SweepDoorClosures(e.Ctx)
	must(t, err)
	if mv := openMoveOf(t, e, tr.TrailerID); sw.Count != 1 || mv.Reason != "RELOCATE" || mv.To.Code == from {
		t.Fatalf("the revisit pass relocates it: %+v %+v", sw, mv)
	}
}

func TestARefusedRelocationInTheSweepFlagsTheDockedTrailer(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	start := e.Store.Now().Add(time.Minute)
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", start)))
	e.Store.SetNow(start)
	sw, err := refusingYard(e).SweepDoorClosures(e.Ctx)
	must(t, err)
	flags := flagsOf(e)
	if sw.Count != 1 || len(flags) != 1 || flags[0].Reason != trailer.DoorClosed || flags[0].TrailerID != tr.TrailerID {
		t.Fatalf("the refused relocation is flagged DOOR_CLOSED: %+v %+v", sw, flags)
	}
}
