package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

// failingAt is a TrailerRepo whose FindAt fails at one location.
type failingAt struct {
	ports.TrailerRepo
	code string
	err  error
}

func (f failingAt) FindAt(ctx context.Context, loc shared.Location) (*trailer.Trailer, error) {
	if loc.Code == f.code {
		return nil, f.err
	}
	return f.TrailerRepo.FindAt(ctx, loc)
}

// sweepPastAFailingDoor docks a trailer at WH1-D1, closes WH1-A1 and WH1-D1 from
// a minute ahead, and sweeps at that start with WH1-A1 failing with err.
func sweepPastAFailingDoor(t *testing.T, err error) (views.Sweep, error) {
	t.Helper()
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	start := e.Store.Now().Add(time.Minute)
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-A1", start)))
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c2", closure("clo-2", "WH1-D1", start)))
	e.Store.SetNow(start)
	deps := yardtest.Deps(e.Store)
	deps.Trailers = failingAt{TrailerRepo: deps.Trailers, code: "WH1-A1", err: err}
	sw, swErr := usecases.New(deps).SweepDoorClosures(e.Ctx)
	if _, findErr := e.Store.Moves().FindOpenByTrailer(e.Ctx, tr.TrailerID); findErr != nil {
		t.Fatalf("the door after the failing one is still swept: %v (sweep %+v, %v)", findErr, sw, swErr)
	}
	return sw, swErr
}

func TestTheSweepContinuesPastAFailingDoorAndReportsIt(t *testing.T) {
	sw, err := sweepPastAFailingDoor(t, errors.New("stored row is corrupt"))
	if sw.Count != 1 || err == nil || !strings.Contains(err.Error(), "WH1-A1") || !strings.Contains(err.Error(), "stored row is corrupt") {
		t.Fatalf("count 1 and the failing door reported: %+v %v", sw, err)
	}
}

func TestADeadlockOrSerializationFailureIsSkipped(t *testing.T) {
	sw, err := sweepPastAFailingDoor(t, fmt.Errorf("%w: deadlock detected", ports.ErrTransactionConflict))
	if sw.Count != 1 || err != nil {
		t.Fatalf("a transaction conflict is a skip, the next pass takes the door: %+v %v", sw, err)
	}
}

func TestTheSweepPagesPastTheFirstHundredDoors(t *testing.T) {
	e := yardEnv()
	e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
	_, tr := dockedFor(t, e, "appt-1")
	start := e.Store.Now().Add(time.Minute)
	for i := 0; i < 101; i++ {
		door := fmt.Sprintf("WH1-A%03d", i) // sorts before WH1-D1
		must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-a"+door, closure("clo-"+door, door, start)))
	}
	must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", start)))
	e.Store.SetNow(start)
	sw, err := e.Yard.SweepDoorClosures(e.Ctx)
	must(t, err)
	if sw.Count != 1 || openMoveOf(t, e, tr.TrailerID).Reason != "FROM_DOOR" {
		t.Fatalf("the trailer behind the first page is relocated: %+v", sw)
	}
}

func TestAFailedRelocationDoesNotBlockTheClosureOrRetirementFact(t *testing.T) {
	for name, c := range map[string]struct {
		err   error
		fatal bool
	}{
		"a refused row is left to the sweep": {shared.Invalid("stored trailer row is corrupt"), false},
		"an infrastructure error is retried": {errors.New("connection reset"), true},
	} {
		t.Run(name, func(t *testing.T) {
			e := yardEnv()
			deps := yardtest.Deps(e.Store)
			deps.Trailers = failingAt{TrailerRepo: deps.Trailers, code: "WH1-D1", err: c.err}
			y := usecases.New(deps)
			closeErr := y.ScheduleClosure(e.Ctx, "ev-c1", closure("clo-1", "WH1-D1", e.Store.Now()))
			retireErr := y.DecommissionSlot(e.Ctx, "ev-d1", "WH1-D1")
			if (closeErr != nil) != c.fatal || (retireErr != nil) != c.fatal {
				t.Fatalf("closure err %v, retirement err %v, want fatal=%v", closeErr, retireErr, c.fatal)
			}
			if c.fatal {
				return
			}
			if closed, _ := e.Store.Closures().Closed(e.Ctx, "WH1-D1", e.Store.Now()); !closed {
				t.Fatal("the closure copy is updated")
			}
			if info, _, _ := e.Store.Locations().Get(e.Ctx, "WH1-D1"); info.Active {
				t.Fatal("the slot copy is retired")
			}
		})
	}
}
