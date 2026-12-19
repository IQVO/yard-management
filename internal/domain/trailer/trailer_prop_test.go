package trailer_test

import (
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
)

var (
	pbtDoor2 = shared.Location{Kind: shared.Door, Code: "WH1-D2"}
	pbtSpot3 = shared.Location{Kind: shared.Spot, Code: "WH1-P3"}
)

// The model-based test of the whole lifecycle is trailer_model_prop_test.go.

// TestTrailerDepartedIsTerminalProp: once DEPARTED, no movement or door command is accepted.
func TestTrailerDepartedIsTerminalProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		tr := parkedForProp(rt)
		now := at(10)
		if err := tr.Depart("visit-out", now); err != nil {
			rt.Fatalf("Depart a parked trailer: %v", err)
		}
		p := placeAt(rapid.SampledFrom([]shared.Location{spot1, spot2, door1, pbtDoor2}).Draw(rt, "target"))
		for name, err := range map[string]error{
			"StartMoving": tr.StartMoving(now), "ArriveAt": tr.ArriveAt(p, now), "Depart": tr.Depart("again", now),
			"StartDoorWork": tr.StartDoorWork(now), "PlaceHold": tr.PlaceHold(trailer.HoldDamaged, now),
			"RecordSeal": tr.RecordSeal("S-9"), "BreakSeal": tr.BreakSeal(now), "RecordLoadState": tr.RecordLoadState(shared.LoadEmpty),
		} {
			if err == nil {
				rt.Fatalf("%s was accepted on a DEPARTED trailer", name)
			}
		}
		if tr.State() != trailer.Departed {
			rt.Fatalf("state %s after commands on a DEPARTED trailer", tr.State())
		}
	})
}

func parkedForProp(t *rapid.T) *trailer.Trailer {
	tr, err := trailer.RecordArrival(arrival())
	if err != nil {
		t.Fatalf("RecordArrival: %v", err)
	}
	if err := tr.ArriveAt(placeAt(rapid.SampledFrom([]shared.Location{spot1, spot2, pbtSpot3}).Draw(t, "spot")), at(1)); err != nil {
		t.Fatalf("ArriveAt: %v", err)
	}
	return tr
}

// TestTrailerDwellProp: the dwell is the whole minutes since arrival, never negative, and the
// dwell alert is raised at most once and only at or past the threshold.
func TestTrailerDwellProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		tr := parkedForProp(rt)
		tr.PullEvents()
		threshold := rapid.Int64Range(-5, 600).Draw(rt, "threshold")
		raised := 0
		for range rapid.IntRange(1, 6).Draw(rt, "sweeps") {
			now := t0.Add(time.Duration(rapid.IntRange(-30, 1200).Draw(rt, "minutes")) * time.Minute)
			dwell := tr.DwellMinutes(now)
			if want := max(int64(now.Sub(t0)/time.Minute), 0); dwell != want {
				rt.Fatalf("DwellMinutes(%v) = %d, want %d", now, dwell, want)
			}
			if tr.SweepDwell(now, threshold) {
				raised++
				if threshold < 1 || dwell < threshold {
					rt.Fatalf("alert raised at dwell %d for threshold %d", dwell, threshold)
				}
			}
		}
		if raised > 1 {
			rt.Fatalf("dwell alert raised %d times", raised)
		}
	})
}
