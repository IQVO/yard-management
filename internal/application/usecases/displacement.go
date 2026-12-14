package usecases

import (
	"context"
	"errors"
	"log/slog"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
)

// relocateDisplaced is policy DisplacedTrailerRelocation (ADR 0022): the
// trailer standing at loc, whose place closed or retired, gets a hostler move
// to the first free spot its placement rules allow (RELOCATE from a spot,
// FROM_DOOR from a door). When none can be requested it is flagged with
// TrailerDisplacementUnresolved: door work in progress (the closure owner
// decides), still secured, or no free compatible spot. A trailer with an open
// move already leaves and is left alone, so a repeated pass requests nothing
// new; the flag is raised once per place. It reports whether it changed
// anything.
func (y *Yard) relocateDisplaced(ctx context.Context, loc shared.Location, reason trailer.DisplacementReason) (bool, error) {
	tr, err := y.d.Trailers.FindAt(ctx, loc)
	if errors.Is(err, ports.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if open, err := y.openMoveID(ctx, tr.ID()); err != nil || open != "" {
		return false, err
	}
	if tr.WorkInProgress() {
		return y.flagDisplaced(ctx, tr, reason, "door work is in progress")
	}
	if tr.State() == trailer.Docked {
		if err := tr.CanLeaveDoor(); err != nil {
			return y.flagDisplaced(ctx, tr, reason, err.Error())
		}
	}
	pol, err := y.policyOf(ctx, tr.SiteID())
	if err != nil {
		return false, err
	}
	spot, err := y.firstFreeSpot(ctx, tr, nil, pol.ParkingZoneIDs())
	switch {
	case errors.Is(err, ErrNoFreeSpot), errors.Is(err, trailer.ErrPlacementRuleViolated):
		return y.flagDisplaced(ctx, tr, reason, err.Error())
	case err != nil:
		return false, err
	}
	mvReason := yardmove.Relocate
	if tr.State() == trailer.Docked {
		mvReason = yardmove.FromDoor
	}
	if _, err := y.newMove(ctx, tr, spot, mvReason, yardmove.Priority{Band: yardmove.DefaultBand}); err != nil {
		return false, err
	}
	return true, nil
}

func (y *Yard) flagDisplaced(ctx context.Context, tr *trailer.Trailer, reason trailer.DisplacementReason, detail string) (bool, error) {
	flagged, err := tr.FlagDisplacement(reason, detail, y.now())
	if err != nil || !flagged {
		return false, err
	}
	return true, y.saveTrailer(ctx, tr)
}

// relocateAtSlot runs DisplacedTrailerRelocation for the trailer at a
// decommissioned slot, of whichever kind the location copy says it is.
func (y *Yard) relocateAtSlot(ctx context.Context, code string) error {
	info, ok, err := y.d.Locations.Get(ctx, code)
	if err != nil || !ok {
		return err
	}
	_, err = y.relocateDisplaced(ctx, shared.Location{Kind: info.Kind, Code: code}, trailer.SlotRetired)
	return nonFatal(ctx, code, err)
}

// relocateAtClosedDoor runs DisplacedTrailerRelocation for the trailer at the
// door of a just-scheduled closure when the door copy says it is closed now
// (a lift that arrived first keeps it open); a future closure waits for the
// sweep, a past one changes nothing.
func (y *Yard) relocateAtClosedDoor(ctx context.Context, c views.Closure) error {
	if c.DoorCode == "" {
		return nil
	}
	closed, err := y.d.Closures.Closed(ctx, c.DoorCode, y.now())
	if err != nil || !closed {
		return err
	}
	_, err = y.relocateDisplaced(ctx, shared.Location{Kind: shared.Door, Code: c.DoorCode}, trailer.DoorClosed)
	return nonFatal(ctx, c.DoorCode, err)
}

// nonFatal keeps a refused relocation from blocking the consumed fact: a
// closure or a retirement is recorded in the local copy even when the trailer
// standing there cannot be handled now (a row the domain refuses, a move or a
// place taken meanwhile). The refusal is logged at INFO; a closed door is tried
// again by every sweep pass, a retired slot is left to the supervisor. An infrastructure error (or a transient conflict) is returned,
// so the event is redelivered.
func nonFatal(ctx context.Context, code string, err error) error {
	refused := errors.Is(err, shared.ErrValidation) || errors.Is(err, shared.ErrIllegalTransition) ||
		errors.Is(err, shared.ErrUnknownLocation) || errors.Is(err, yardmove.ErrTrailerHasOpenMove) ||
		errors.Is(err, trailer.ErrLocationOccupied) || errors.Is(err, yardmove.ErrDestinationReserved)
	if err == nil || !refused {
		return err
	}
	slog.InfoContext(ctx, "displaced trailer not relocated now",
		"location_code", code, "error", err.Error())
	return nil
}
