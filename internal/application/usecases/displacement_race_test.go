package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

// racingMoves is a MoveRepo whose first Save loses a race to another writer.
type racingMoves struct {
	ports.MoveRepo
	lost *bool
	err  error
}

func (r racingMoves) Save(ctx context.Context, m *yardmove.Move) error {
	if !*r.lost {
		*r.lost = true
		return r.err
	}
	return r.MoveRepo.Save(ctx, m)
}

func TestARaceOnTheRelocationRedeliversTheClosureAndTheRetryCommitsIt(t *testing.T) {
	for _, race := range []error{yardmove.ErrTrailerHasOpenMove, yardmove.ErrDestinationReserved} {
		t.Run(race.Error(), func(t *testing.T) {
			e := yardEnv()
			e.Book(appointment("appt-1", "WH1-D1", yardtest.T0))
			_, tr := dockedFor(t, e, "appt-1")
			lost := false
			deps := yardtest.Deps(e.Store)
			deps.Moves = racingMoves{MoveRepo: deps.Moves, lost: &lost, err: fmt.Errorf("%w: uq_yard_moves", race)}
			y := usecases.New(deps)
			c := closure("clo-1", "WH1-D1", e.Store.Now())
			if err := y.ScheduleClosure(e.Ctx, "ev-c1", c); !errors.Is(err, race) {
				t.Fatalf("the race is returned so the event is redelivered: %v", err)
			}
			if closed, _ := e.Store.Closures().Closed(e.Ctx, "WH1-D1", e.Store.Now()); closed {
				t.Fatal("nothing of the failed delivery is committed")
			}
			must(t, y.ScheduleClosure(e.Ctx, "ev-c1", c)) // the redelivery
			if closed, _ := e.Store.Closures().Closed(e.Ctx, "WH1-D1", e.Store.Now()); !closed {
				t.Fatal("the redelivery commits the copy")
			}
			if mv := openMoveOf(t, e, tr.TrailerID); mv.Reason != "FROM_DOOR" {
				t.Fatalf("and the relocation: %+v", mv)
			}
		})
	}
}
