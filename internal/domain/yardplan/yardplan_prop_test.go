package yardplan_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
)

var pbtNow = time.Date(2026, 11, 5, 18, 0, 0, 0, time.UTC)

func pbtClock(t *rapid.T) yardplan.Clock {
	c := yardplan.Clock{FreeTimeMinutes: rapid.SampledFrom([]int{0, 0, 30, 90}).Draw(t, "freeTime")}
	c.DwellThresholdMinutes = map[shared.TrailerKind]int64{}
	for _, k := range shared.TrailerKinds {
		if v := rapid.Int64Range(0, 300).Draw(t, "threshold"); v > 0 {
			c.DwellThresholdMinutes[k] = v
		}
	}
	return c
}

// TestFindMissingCheckOutsProp: every open visit is exactly one of gap, unjudged or within its
// limit; a gap is strictly over the limit by OverMinutes = minutes - limit > 0; the gaps are the
// most-over first, then by id; the input is not reordered.
func TestFindMissingCheckOutsProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		clock := pbtClock(rt)
		visits := pbtDrawVisits(rt)
		input := slices.Clone(visits)
		out := yardplan.FindMissingCheckOuts(visits, clock, pbtNow)
		if !slices.EqualFunc(input, visits, func(a, b yardplan.OpenVisit) bool { return a.VisitID == b.VisitID }) {
			rt.Fatal("the input was reordered")
		}
		gap, unjudged := map[string]yardplan.VisitGap{}, map[string]bool{}
		for _, g := range out.Gaps {
			gap[g.VisitID] = g
		}
		for _, u := range out.Unjudged {
			unjudged[u] = true
		}
		if len(gap) != len(out.Gaps) || len(unjudged) != len(out.Unjudged) {
			rt.Fatalf("duplicates in %+v", out)
		}
		for _, v := range visits {
			pbtCheckVisit(rt, v, clock, gap, unjudged)
		}
		if !slices.IsSortedFunc(out.Gaps, func(a, b yardplan.VisitGap) int {
			if a.OverMinutes != b.OverMinutes {
				return int(b.OverMinutes - a.OverMinutes)
			}
			return strings.Compare(a.VisitID, b.VisitID)
		}) || !slices.IsSorted(out.Unjudged) {
			rt.Fatalf("not ordered: %+v", out)
		}
	})
}

func pbtDrawVisits(rt *rapid.T) []yardplan.OpenVisit {
	n := rapid.IntRange(0, 10).Draw(rt, "visits")
	visits := make([]yardplan.OpenVisit, 0, n)
	for i := range n {
		var kinds []shared.TrailerKind
		for range rapid.IntRange(0, 2).Draw(rt, "kinds") {
			kinds = append(kinds, rapid.SampledFrom(shared.TrailerKinds).Draw(rt, "kind"))
		}
		visits = append(visits, yardplan.OpenVisit{
			VisitID: fmt.Sprintf("v%02d", i), Kinds: kinds,
			ArrivedAt: pbtNow.Add(-time.Duration(rapid.IntRange(-20, 600).Draw(rt, "ago")) * time.Minute),
		})
	}
	return visits
}

// pbtCheckVisit: a visit is a gap, unjudged, or neither, as its limit and minutes on site say.
func pbtCheckVisit(rt *rapid.T, v yardplan.OpenVisit, clock yardplan.Clock, gap map[string]yardplan.VisitGap, unjudged map[string]bool) {
	limit, _, ok := yardplan.VisitLimit(clock, v.Kinds)
	minutes := yardplan.DwellMinutes(v.ArrivedAt, pbtNow)
	g, isGap := gap[v.VisitID]
	switch {
	case !ok:
		if !unjudged[v.VisitID] || isGap {
			rt.Fatalf("%s has no limit but is gap=%v unjudged=%v", v.VisitID, isGap, unjudged[v.VisitID])
		}
	case minutes > limit:
		if !isGap || unjudged[v.VisitID] || g.MinutesOnSite != minutes || g.LimitMinutes != limit || g.OverMinutes != minutes-limit || g.OverMinutes <= 0 {
			rt.Fatalf("%s at %d min over limit %d: gap %+v", v.VisitID, minutes, limit, g)
		}
	default:
		if isGap || unjudged[v.VisitID] {
			rt.Fatalf("%s at %d min within limit %d is gap=%v unjudged=%v", v.VisitID, minutes, limit, isGap, unjudged[v.VisitID])
		}
	}
}

// TestClockRemainingProp: remaining time is the limit minus the dwell (free time wins over the
// kind threshold), BasisNone gives 0, and it never grows as the dwell grows.
func TestClockRemainingProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		clock := pbtClock(rt)
		kind := rapid.SampledFrom(shared.TrailerKinds).Draw(rt, "kind")
		d1 := rapid.Int64Range(0, 1000).Draw(rt, "d1")
		d2 := rapid.Int64Range(d1, 1001).Draw(rt, "d2")
		r1, b1 := clock.Remaining(kind, d1)
		r2, b2 := clock.Remaining(kind, d2)
		if b1 != b2 || r2 > r1 || (b1 != yardplan.BasisNone && r1-r2 != d2-d1) || (b1 == yardplan.BasisNone && (r1 != 0 || r2 != 0)) {
			rt.Fatalf("Remaining(%s, %d) = %d %s; Remaining(%s, %d) = %d %s", kind, d1, r1, b1, kind, d2, r2, b2)
		}
		if clock.FreeTimeMinutes > 0 && (b1 != yardplan.BasisFreeTime || r1 != int64(clock.FreeTimeMinutes)-d1) {
			rt.Fatalf("declared free time %d did not win: %d %s", clock.FreeTimeMinutes, r1, b1)
		}
	})
}

// TestDwellMinutesProp: whole minutes, never negative, additive over a split point.
func TestDwellMinutesProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		a := pbtNow.Add(time.Duration(rapid.IntRange(0, 100000).Draw(rt, "a")) * time.Second)
		mid := a.Add(time.Duration(rapid.IntRange(0, 100000).Draw(rt, "mid")) * time.Minute)
		end := mid.Add(time.Duration(rapid.IntRange(0, 100000).Draw(rt, "end")) * time.Minute)
		if got := yardplan.DwellMinutes(end, a); got != 0 {
			rt.Fatalf("a negative span gave %d", got)
		}
		whole := yardplan.DwellMinutes(a, end)
		if whole != int64(end.Sub(a)/time.Minute) || whole < yardplan.DwellMinutes(a, mid) {
			rt.Fatalf("DwellMinutes(%v, %v) = %d", a, end, whole)
		}
	})
}

// TestFindUnseenOnBoardProp: one row per unit, never a unit on the board or a blank one, the
// latest sighting wins, newest first.
func TestFindUnseenOnBoardProp(t *testing.T) {
	units := []string{"", "U1", "U2", "U3", "U4"}
	rapid.Check(t, func(rt *rapid.T) {
		var sightings []yardplan.Sighting
		for i := range rapid.IntRange(0, 12).Draw(rt, "n") {
			sightings = append(sightings, yardplan.Sighting{
				YardCheckID: fmt.Sprintf("yck-%d", i), UnitNumber: rapid.SampledFrom(units).Draw(rt, "unit"), LocationCode: "L",
				ClosedAt: pbtNow.Add(time.Duration(rapid.IntRange(0, 5).Draw(rt, "at")) * time.Hour),
			})
		}
		board := rapid.SliceOf(rapid.SampledFrom(units)).Draw(rt, "board")
		out := yardplan.FindUnseenOnBoard(sightings, board)
		seen := pbtCheckUnseenRows(rt, sightings, board, out)
		for _, s := range sightings {
			if s.UnitNumber != "" && !slices.Contains(board, s.UnitNumber) && !seen[s.UnitNumber] {
				rt.Fatalf("unit %s was sighted, is not on the board and is missing from %+v", s.UnitNumber, out)
			}
		}
	})
}

func pbtCheckUnseenRows(rt *rapid.T, sightings []yardplan.Sighting, board []string, out []yardplan.UnseenTrailer) map[string]bool {
	seen := map[string]bool{}
	for i, u := range out {
		if u.UnitNumber == "" || slices.Contains(board, u.UnitNumber) || seen[u.UnitNumber] {
			rt.Fatalf("bad row %+v (board %v)", u, board)
		}
		seen[u.UnitNumber] = true
		for _, s := range sightings {
			if s.UnitNumber == u.UnitNumber && s.ClosedAt.After(u.SeenAt) {
				rt.Fatalf("%s: row shows %v but %v is later", u.UnitNumber, u.SeenAt, s.ClosedAt)
			}
		}
		if i > 0 && out[i-1].SeenAt.Before(u.SeenAt) {
			rt.Fatalf("not newest first: %+v", out)
		}
	}
	return seen
}
