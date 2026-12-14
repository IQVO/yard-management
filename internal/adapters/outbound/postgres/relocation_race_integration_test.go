//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/adapters/outbound/postgres"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
	"github.com/claudioed/yard-management/internal/testing/pgtest"
)

// A relocation that loses the one-open-move-per-trailer race inside the
// closure consumer's unit of work: Postgres aborts the transaction, so the
// consumer returns the race, nothing of the delivery (claim, closure copy) is
// committed, and the redelivery, which sees the winner's move, commits both.
func TestARaceOnTheRelocationRedeliversTheClosureAndTheRetryCommitsTheCopy(t *testing.T) {
	pool := pgtest.NewPool(t)
	ctx := context.Background()
	moves, closures, processed := postgres.NewMoves(pool), postgres.NewClosures(pool), postgres.NewProcessedEvents(pool)
	uow := postgres.NewUnitOfWork(pool)
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	req := func(id, to string) *yardmove.Move {
		mv, err := yardmove.Request(yardmove.RequestInput{
			ID: id, SiteID: "WH1", TrailerID: "trl-1", Performer: yardmove.Hostler,
			From: shared.Location{Kind: shared.Door, Code: "WH1-D1"}, To: shared.Location{Kind: shared.Spot, Code: to},
			Reason: yardmove.FromDoor, Priority: yardmove.Priority{Band: yardmove.DefaultBand}, At: at,
		})
		if err != nil {
			t.Fatal(err)
		}
		return mv
	}
	closure := views.Closure{ID: "clo-1", SiteID: "WH1", DoorCode: "WH1-D1", From: at, To: at.Add(time.Hour)}
	if err := moves.Save(ctx, req("mv-winner", "WH1-P1")); err != nil {
		t.Fatal(err)
	}
	delivery := func(relocate func(ctx context.Context) error) error {
		return uow.Do(ctx, func(ctx context.Context) error {
			if first, err := processed.Claim(ctx, "ev-close-1"); err != nil || !first {
				return err
			}
			if err := closures.Schedule(ctx, closure); err != nil {
				return err
			}
			return relocate(ctx)
		})
	}

	err := delivery(func(ctx context.Context) error { return moves.Save(ctx, req("mv-relocation", "WH1-P2")) })
	if !errors.Is(err, yardmove.ErrTrailerHasOpenMove) {
		t.Fatalf("the race is returned, so the event is redelivered: %v", err)
	}
	if c, p := pgtest.Count(t, pool, "door_closures"), pgtest.Count(t, pool, "processed_events"); c != 0 || p != 0 {
		t.Fatalf("nothing of the failed delivery is committed: closures=%d processed=%d", c, p)
	}

	err = delivery(func(ctx context.Context) error {
		if _, err := moves.FindOpenByTrailer(ctx, "trl-1"); err != nil {
			return err // the retry sees the winner's move and requests nothing
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the redelivery commits: %v", err)
	}
	if c, p := pgtest.Count(t, pool, "door_closures"), pgtest.Count(t, pool, "processed_events"); c != 1 || p != 1 {
		t.Fatalf("the redelivery commits the copy and the claim: closures=%d processed=%d", c, p)
	}
}
