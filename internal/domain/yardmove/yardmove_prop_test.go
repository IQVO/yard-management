package yardmove_test

import (
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/yardmove"
)

// TestBandForMinutesProp: the priority band is 1..9 and never improves as the due time moves away.
func TestBandForMinutesProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		a := rapid.IntRange(-1000, 2000).Draw(rt, "a")
		b := rapid.IntRange(a, 2001).Draw(rt, "b")
		ba, bb := yardmove.BandForMinutes(a), yardmove.BandForMinutes(b)
		if ba < 1 || bb > 9 || ba > bb || yardmove.BandForMinutes(-1000) != 1 || yardmove.BandForMinutes(100000) != 9 {
			rt.Fatalf("BandForMinutes(%d)=%d, BandForMinutes(%d)=%d: want 1 <= band(a) <= band(b) <= 9", a, ba, b, bb)
		}
	})
}

// TestBandForMinutesBoundariesProp: the band is the documented bucket of the minutes to the window
// start (a reference table: <=0 -> 1, <=5 -> 2, <=10 -> 3, <=15 -> 4, <=30 -> 5, <=60 -> 6,
// <=120 -> 7, <=240 -> 8, else 9), checked on every bucket edge and its neighbours.
func TestBandForMinutesBoundariesProp(t *testing.T) {
	edges := []struct{ upTo, band int }{{0, 1}, {5, 2}, {10, 3}, {15, 4}, {30, 5}, {60, 6}, {120, 7}, {240, 8}}
	want := func(m int) int {
		for _, e := range edges {
			if m <= e.upTo {
				return e.band
			}
		}
		return 9
	}
	rapid.Check(t, func(rt *rapid.T) {
		e := rapid.SampledFrom(edges).Draw(rt, "edge")
		m := e.upTo + rapid.IntRange(-1, 1).Draw(rt, "offset")
		if got := yardmove.BandForMinutes(m); got != want(m) {
			rt.Fatalf("BandForMinutes(%d) = %d, want %d", m, got, want(m))
		}
	})
}
