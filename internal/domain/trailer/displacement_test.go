package trailer_test

import (
	"testing"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
)

func TestFlagDisplacementRaisesOncePerPlace(t *testing.T) {
	tr := docked(t)
	v := tr.Version()
	ok, err := tr.FlagDisplacement(trailer.DoorClosed, "no free compatible spot", at(5))
	must(t, err)
	if !ok || tr.Version() != v+1 {
		t.Fatalf("flagged=%v version=%d", ok, tr.Version())
	}
	e := only(t, tr)
	header(t, e, "TrailerDisplacementUnresolved", at(5))
	eq(t, data(t, e), map[string]any{
		"trailer_id": "trl-1", "site_id": "WH1", "visit_id": "visit-1", "location_kind": "DOOR", "location_code": "WH1-D1",
		"reason": "DOOR_CLOSED", "door_work": "WAITING", "detail": "no free compatible spot", "flagged_at": shared.Stamp(at(5)), "version": float64(v + 1),
	})
	if when, from := tr.DisplacementFlaggedAt(); !when.Equal(at(5)) || from != "WH1-D1" {
		t.Fatalf("recorded %v %q", when, from)
	}
	if ok, err := tr.FlagDisplacement(trailer.DoorClosed, "again", at(6)); err != nil || ok || len(tr.PullEvents()) != 0 || tr.Version() != v+1 {
		t.Fatalf("a second flag at the same place raises nothing: ok=%v err=%v", ok, err)
	}
	restored, err := trailer.Restore(tr.Snapshot())
	must(t, err)
	if ok, _ := restored.FlagDisplacement(trailer.SlotRetired, "", at(7)); ok {
		t.Fatal("the snapshot keeps the flag")
	}
}

func TestFlagDisplacementOnAParkedTrailerHasNoDoorWork(t *testing.T) {
	tr := parked(t)
	ok, err := tr.FlagDisplacement(trailer.SlotRetired, "x", at(5))
	must(t, err)
	d := data(t, only(t, tr))
	if !ok || d["door_work"] != nil || d["location_kind"] != "SPOT" || d["reason"] != "SLOT_RETIRED" {
		t.Fatalf("flag %v %v", ok, d)
	}
}

func TestFlagDisplacementRefusesAnUnknownReasonAndIgnoresATrailerOnTheMove(t *testing.T) {
	tr := docked(t)
	if _, err := tr.FlagDisplacement("FLOODED", "", at(5)); err == nil {
		t.Fatal("an unknown reason is invalid")
	}
	moving := newTrailer(t)
	if ok, err := moving.FlagDisplacement(trailer.DoorClosed, "", at(5)); ok || err != nil || len(moving.PullEvents()) != 0 {
		t.Fatalf("an IN_MOVE trailer is not flagged: %v %v", ok, err)
	}
	if trailer.DisplacementReason("").Valid() || !trailer.DoorClosed.Valid() || !trailer.SlotRetired.Valid() {
		t.Fatal("Valid")
	}
}

func TestWorkInProgressIsOnlyDoorWorkUnderWay(t *testing.T) {
	tr := docked(t)
	if tr.WorkInProgress() {
		t.Fatal("WAITING is not in progress")
	}
	must(t, tr.StartDoorWork(at(2)))
	if !tr.WorkInProgress() {
		t.Fatal("IN_PROGRESS")
	}
	if parked(t).WorkInProgress() {
		t.Fatal("a parked trailer has no door work")
	}
}

func TestTheDisplacementMarkerIsClearedWhenTheTrailerLeaves(t *testing.T) {
	tr := docked(t)
	if ok, err := tr.FlagDisplacement(trailer.DoorClosed, "no free compatible spot", at(5)); err != nil || !ok {
		t.Fatalf("first flag: %v %v", ok, err)
	}
	tr.PullEvents()
	must(t, tr.StartMoving(at(6)))
	if when, from := tr.DisplacementFlaggedAt(); !when.IsZero() || from != "" {
		t.Fatalf("leaving the place clears the marker: %v %q", when, from)
	}
	must(t, tr.ArriveAt(placeAt(spot2), at(7)))
	must(t, tr.StartMoving(at(8)))
	must(t, tr.ArriveAt(placeAt(door1), at(9)))
	tr.PullEvents()
	ok, err := tr.FlagDisplacement(trailer.DoorClosed, "no free compatible spot", at(20))
	if err != nil || !ok {
		t.Fatalf("a new stay at the same door is flagged again: ok=%v err=%v", ok, err)
	}
}
