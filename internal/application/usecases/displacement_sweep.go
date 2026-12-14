package usecases

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
)

// closureSweepPage is how many closed doors, or flagged trailers, one read of
// the sweep takes.
const closureSweepPage = 100

// SweepDoorClosures is the DoorClosureSweep (ADR 0022), in two passes:
//
//  1. every door under a closure that is effective now (its start reached
//     since the closure was scheduled) runs DisplacedTrailerRelocation for the
//     trailer docked there;
//  2. every trailer flagged as displaced whose place is still unusable (a
//     closed door, or a spot or door facility-layout retired) is tried again,
//     so it is relocated once a spot frees, its door work ends or its securing
//     is released; it is never flagged twice for the same stay.
//
// Both passes read in pages; each place is its own unit of work, and a place
// that changed meanwhile is skipped and taken by the next pass. Count is the
// number of trailers that got a move or a flag; a second pass counts none.
func (y *Yard) SweepDoorClosures(ctx context.Context) (views.Sweep, error) {
	now := y.now()
	doors, doorsErr := y.sweepClosedDoors(ctx)
	flagged, flaggedErr := y.sweepFlagged(ctx)
	return views.Sweep{SweptAt: now, Count: doors + flagged}, errors.Join(doorsErr, flaggedErr)
}

func (y *Yard) sweepClosedDoors(ctx context.Context) (int, error) {
	now := y.now()
	count, after := 0, ""
	var failed []error
	for {
		doors, err := y.d.Closures.EffectiveDoors(ctx, now, after, closureSweepPage)
		if err != nil {
			return count, err
		}
		for _, door := range doors {
			loc := shared.Location{Kind: shared.Door, Code: door}
			changed, err := y.sweepPlace(ctx, loc, trailer.DoorClosed)
			count, failed = tally(ctx, loc, changed, err, count, failed)
		}
		if len(doors) < closureSweepPage {
			return count, errors.Join(failed...)
		}
		after = doors[len(doors)-1]
	}
}

func (y *Yard) sweepFlagged(ctx context.Context) (int, error) {
	count, after := 0, ""
	var failed []error
	for {
		page, err := y.d.Trailers.ListDisplaced(ctx, after, closureSweepPage)
		if err != nil {
			return count, err
		}
		for _, tr := range page {
			reason, unusable, err := y.unusable(ctx, tr.Location())
			changed := false
			if err == nil && unusable {
				changed, err = y.sweepPlace(ctx, tr.Location(), reason)
			}
			count, failed = tally(ctx, tr.Location(), changed, err, count, failed)
		}
		if len(page) < closureSweepPage {
			return count, errors.Join(failed...)
		}
		after = page[len(page)-1].ID()
	}
}

// unusable reports why the place can no longer hold a trailer: retired in the
// location copy, or a door under an effective closure.
func (y *Yard) unusable(ctx context.Context, loc shared.Location) (trailer.DisplacementReason, bool, error) {
	info, ok, err := y.d.Locations.Get(ctx, loc.Code)
	if err != nil {
		return "", false, err
	}
	if !ok || !info.Active {
		return trailer.SlotRetired, true, nil
	}
	if loc.Kind != shared.Door {
		return "", false, nil
	}
	closed, err := y.d.Closures.Closed(ctx, loc.Code, y.now())
	return trailer.DoorClosed, closed, err
}

func (y *Yard) sweepPlace(ctx context.Context, loc shared.Location, reason trailer.DisplacementReason) (bool, error) {
	var changed bool
	err := y.atomically(ctx, func(ctx context.Context) error {
		var err error
		changed, err = y.relocateDisplaced(ctx, loc, reason)
		return err
	})
	if isSweepSkip(err) {
		return false, nil
	}
	return changed, err
}

// isSweepSkip reports the refusals that only mean "this row changed while the
// pass ran": the next pass takes it.
func isSweepSkip(err error) bool {
	return errors.Is(err, ports.ErrConcurrentModification) || errors.Is(err, yardmove.ErrTrailerHasOpenMove) || errors.Is(err, trailer.ErrLocationOccupied) ||
		errors.Is(err, ports.ErrTransactionConflict)
}

// tally counts a place the sweep changed; a place that failed is logged at
// INFO with its code and kept for the joined error, and the pass goes on, so
// one bad row never starves the places after it.
func tally(ctx context.Context, loc shared.Location, changed bool, err error, count int, failed []error) (int, []error) {
	if err != nil {
		slog.InfoContext(ctx, "door-closure sweep could not handle a place; the next pass retries it",
			"location_kind", string(loc.Kind), "location_code", loc.Code, "error", err.Error())
		return count, append(failed, fmt.Errorf("%s %s: %w", loc.Kind, loc.Code, err))
	}
	if changed {
		count++
	}
	return count, failed
}
