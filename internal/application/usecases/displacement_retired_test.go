package usecases_test

import (
	"fmt"
	"testing"
	"time"
)

// A trailer whose relocation off a retired slot was cancelled stands there
// with no open move and no flag; the sweep takes it again, as it takes a
// trailer at a closed door.
func TestACancelledRelocationOffARetiredSlotIsTakenAgainByTheSweep(t *testing.T) {
	for _, claimed := range []bool{false, true} {
		t.Run(fmt.Sprintf("claimed=%v", claimed), func(t *testing.T) {
			e := yardEnv()
			_, tr := arrived(t, e)
			from := tr.Location.Code
			must(t, e.Yard.DecommissionSlot(e.Ctx, "ev-d1", from))
			mv := openMoveOf(t, e, tr.TrailerID)
			if claimed {
				claim(t, e, "hostler-a")
			}
			_, err := e.Yard.CancelMove(e.Ctx, mv.MoveID, "supervisor")
			must(t, err)
			if got := trailerOf(t, e, tr.TrailerID); got.State != "PARKED" || got.Location.Code != from {
				t.Fatalf("the trailer is back at the retired slot: %+v", got)
			}
			e.Store.SetNow(e.Store.Now().Add(time.Hour))
			sw, err := e.Yard.SweepDoorClosures(e.Ctx)
			must(t, err)
			if again := openMoveOf(t, e, tr.TrailerID); sw.Count != 1 || again.MoveID == mv.MoveID || again.Reason != "RELOCATE" {
				t.Fatalf("a new relocation is requested: %+v %+v", sw, again)
			}
			if sw, _ = e.Yard.SweepDoorClosures(e.Ctx); sw.Count != 0 {
				t.Fatalf("a second pass changes nothing: %+v", sw)
			}
		})
	}
}
