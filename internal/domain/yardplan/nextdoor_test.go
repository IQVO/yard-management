package yardplan_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
)

var t0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// arrived returns the arrival instant of a trailer that has been on site for dwell minutes at t0.
func arrived(dwell int) time.Time { return t0.Add(-time.Duration(dwell) * time.Minute) }

func waiting(id string, dwell int) yardplan.Waiting {
	return yardplan.Waiting{TrailerID: id, UnitNumber: "U-" + id, Kind: shared.KindDryVan, ArrivedAt: arrived(dwell)}
}

func ids(rows []yardplan.Row) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.TrailerID)
	}
	return out
}

func wantOrder(t *testing.T, got []yardplan.Row, want ...string) {
	t.Helper()
	if g := ids(got); !slices.Equal(g, want) {
		t.Fatalf("order = %v, want %v", g, want)
	}
}

var freeTime120 = yardplan.Clock{FreeTimeMinutes: 120}

func TestClockRemaining(t *testing.T) {
	dry := shared.KindDryVan
	cases := []struct {
		name      string
		clock     yardplan.Clock
		dwell     int64
		want      int64
		wantBasis yardplan.Basis
	}{
		{"free time wins over a dwell threshold", yardplan.Clock{FreeTimeMinutes: 120, DwellThresholdMinutes: map[shared.TrailerKind]int64{dry: 500}}, 30, 90, yardplan.BasisFreeTime},
		{"free time of one minute is a clock", yardplan.Clock{FreeTimeMinutes: 1}, 0, 1, yardplan.BasisFreeTime},
		{"past the free time is negative", freeTime120, 150, -30, yardplan.BasisFreeTime},
		{"exactly at the free time is zero", freeTime120, 120, 0, yardplan.BasisFreeTime},
		{"no free time falls back to the kind threshold", yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{dry: 240}}, 40, 200, yardplan.BasisDwellThreshold},
		{"a threshold of one minute is a clock", yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{dry: 1}}, 0, 1, yardplan.BasisDwellThreshold},
		{"a threshold of another kind does not count", yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{shared.KindReefer: 240}}, 40, 0, yardplan.BasisNone},
		{"a zero threshold is no clock", yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{dry: 0}}, 40, 0, yardplan.BasisNone},
		{"nothing declared is no clock", yardplan.Clock{}, 40, 0, yardplan.BasisNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, basis := tc.clock.Remaining(dry, tc.dwell)
			if got != tc.want || basis != tc.wantBasis {
				t.Fatalf("Remaining = %d, %s; want %d, %s", got, basis, tc.want, tc.wantBasis)
			}
		})
	}
}

func TestDwellMinutesFloorsAndClamps(t *testing.T) {
	cases := []struct {
		name string
		from time.Time
		want int64
	}{
		{"whole minutes", t0.Add(-90 * time.Minute), 90},
		{"a partial minute is not counted", t0.Add(-90*time.Minute - 59*time.Second), 90},
		{"one minute", t0.Add(-time.Minute), 1},
		{"under a minute is zero", t0.Add(-59 * time.Second), 0},
		{"arrival in the future is zero, never negative", t0.Add(10 * time.Minute), 0},
	}
	for _, tc := range cases {
		if got := yardplan.DwellMinutes(tc.from, t0); got != tc.want {
			t.Errorf("%s: DwellMinutes = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestRankNextDoorOrdersByRemainingFreeMinutesAscending(t *testing.T) {
	// remaining = 120 - dwell: B has 10 left, C has 40, A has 90, D is already 20 past.
	in := []yardplan.Waiting{waiting("A", 30), waiting("B", 110), waiting("C", 80), waiting("D", 140)}
	got := yardplan.RankNextDoor(in, freeTime120, t0)
	wantOrder(t, got.Rows, "D", "B", "C", "A")
	wantRemaining := []int64{-20, 10, 40, 90}
	for i, r := range got.Rows {
		if r.Rank != i+1 {
			t.Errorf("row %d has rank %d", i, r.Rank)
		}
		if r.RemainingMinutes == nil || *r.RemainingMinutes != wantRemaining[i] {
			t.Errorf("row %s remaining = %v, want %d", r.TrailerID, r.RemainingMinutes, wantRemaining[i])
		}
		if r.Basis != yardplan.BasisFreeTime {
			t.Errorf("row %s basis = %s", r.TrailerID, r.Basis)
		}
	}
}

func TestRankNextDoorReasonCodes(t *testing.T) {
	dry := shared.KindDryVan
	threshold := yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{dry: 100}}
	cases := []struct {
		name  string
		clock yardplan.Clock
		dwell int
		want  yardplan.ReasonCode
	}{
		{"free time left", freeTime120, 119, yardplan.ReasonFreeTimeRunning},
		{"free time used up exactly", freeTime120, 120, yardplan.ReasonFreeTimeExhausted},
		{"free time exceeded", freeTime120, 200, yardplan.ReasonFreeTimeExhausted},
		{"threshold not reached", threshold, 99, yardplan.ReasonDwellThresholdRunning},
		{"threshold reached exactly", threshold, 100, yardplan.ReasonDwellThresholdReached},
		{"threshold exceeded", threshold, 300, yardplan.ReasonDwellThresholdReached},
		{"no clock", yardplan.Clock{}, 50, yardplan.ReasonNoClock},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := yardplan.RankNextDoor([]yardplan.Waiting{waiting("A", tc.dwell)}, tc.clock, t0)
			if len(got.Rows) != 1 || got.Rows[0].Reason != tc.want {
				t.Fatalf("rows = %+v, want reason %s", got.Rows, tc.want)
			}
		})
	}
}

func TestRankNextDoorBreaksTiesByDwellThenConstraintThenTrailerID(t *testing.T) {
	t.Run("equal remaining: longer dwell first", func(t *testing.T) {
		// Two dry vans of different kinds measured against thresholds that leave 50 minutes each,
		// the second after longer on site.
		clock := yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{shared.KindDryVan: 100, shared.KindReefer: 150}}
		a := waiting("A", 50)
		b := waiting("B", 100)
		b.Kind = shared.KindReefer
		got := yardplan.RankNextDoor([]yardplan.Waiting{a, b}, clock, t0)
		wantOrder(t, got.Rows, "B", "A")
	})
	t.Run("equal remaining and dwell: hazmat before reefer before none", func(t *testing.T) {
		none := waiting("A", 60)
		reefer := waiting("B", 60)
		reefer.NeedsTemperatureControl = true
		hazmat := waiting("C", 60)
		hazmat.HazmatClass = "3"
		got := yardplan.RankNextDoor([]yardplan.Waiting{none, reefer, hazmat}, freeTime120, t0)
		wantOrder(t, got.Rows, "C", "B", "A")
		for id, want := range map[string]yardplan.Constraint{"C": yardplan.ConstraintHazmat, "B": yardplan.ConstraintReefer, "A": yardplan.ConstraintNone} {
			for _, r := range got.Rows {
				if r.TrailerID == id && r.Constraint != want {
					t.Errorf("%s constraint = %q, want %q", id, r.Constraint, want)
				}
			}
		}
	})
	t.Run("a trailer that is both hazmat and reefer ranks as hazmat", func(t *testing.T) {
		both := waiting("A", 60)
		both.HazmatClass, both.NeedsTemperatureControl = "2.1", true
		reefer := waiting("B", 60)
		reefer.NeedsTemperatureControl = true
		got := yardplan.RankNextDoor([]yardplan.Waiting{reefer, both}, freeTime120, t0)
		wantOrder(t, got.Rows, "A", "B")
		if got.Rows[0].Constraint != yardplan.ConstraintHazmat {
			t.Errorf("constraint = %q", got.Rows[0].Constraint)
		}
	})
	t.Run("everything equal: trailer id ascending", func(t *testing.T) {
		got := yardplan.RankNextDoor([]yardplan.Waiting{waiting("C", 60), waiting("A", 60), waiting("B", 60)}, freeTime120, t0)
		wantOrder(t, got.Rows, "A", "B", "C")
	})
	t.Run("remaining outranks dwell: less time left wins even with a shorter stay", func(t *testing.T) {
		// Reefer has a smaller threshold: 60 - 50 = 10 left after 50 minutes; dry van 200 - 150 = 50 left after 150.
		clock := yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{shared.KindDryVan: 200, shared.KindReefer: 60}}
		long := waiting("A", 150)
		short := waiting("B", 50)
		short.Kind = shared.KindReefer
		got := yardplan.RankNextDoor([]yardplan.Waiting{long, short}, clock, t0)
		wantOrder(t, got.Rows, "B", "A")
	})
	t.Run("dwell outranks constraint", func(t *testing.T) {
		clock := yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{shared.KindDryVan: 200, shared.KindReefer: 150}}
		plainLong := waiting("A", 100) // 100 left, dwell 100
		hazShort := waiting("B", 50)   // 100 left, dwell 50
		hazShort.Kind = shared.KindReefer
		hazShort.HazmatClass = "3"
		got := yardplan.RankNextDoor([]yardplan.Waiting{hazShort, plainLong}, clock, t0)
		wantOrder(t, got.Rows, "A", "B")
	})
}

func TestRankNextDoorTrailersWithoutAClockRankLastByDwell(t *testing.T) {
	clock := yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{shared.KindDryVan: 100}}
	noClockShort := waiting("A", 10)
	noClockShort.Kind = shared.KindFlatbed
	noClockLong := waiting("B", 500)
	noClockLong.Kind = shared.KindFlatbed
	timed := waiting("C", 5) // 95 minutes left
	got := yardplan.RankNextDoor([]yardplan.Waiting{noClockShort, noClockLong, timed}, clock, t0)
	wantOrder(t, got.Rows, "C", "B", "A")
	for _, r := range got.Rows[1:] {
		if r.RemainingMinutes != nil || r.Basis != yardplan.BasisNone || r.Reason != yardplan.ReasonNoClock {
			t.Errorf("row %s = %+v, want no remaining, no basis", r.TrailerID, r)
		}
	}
	if got.Rows[0].RemainingMinutes == nil {
		t.Error("the timed row lost its remaining minutes")
	}
}

func TestRankNextDoorExcludesHeldAndMovingTrailersWithAReason(t *testing.T) {
	held := waiting("H", 300)
	held.Hold = "DAMAGED"
	moving := waiting("M", 300)
	moving.OpenMove = true
	both := waiting("B", 300)
	both.Hold, both.OpenMove = "SECURITY", true
	ok := waiting("A", 10)
	got := yardplan.RankNextDoor([]yardplan.Waiting{held, moving, both, ok}, freeTime120, t0)
	wantOrder(t, got.Rows, "A")
	want := []yardplan.Excluded{
		{TrailerID: "B", UnitNumber: "U-B", Reason: yardplan.ExcludedOnHold, Detail: "SECURITY"},
		{TrailerID: "H", UnitNumber: "U-H", Reason: yardplan.ExcludedOnHold, Detail: "DAMAGED"},
		{TrailerID: "M", UnitNumber: "U-M", Reason: yardplan.ExcludedOpenMove},
	}
	if !slices.Equal(got.Excluded, want) {
		t.Fatalf("excluded = %+v, want %+v", got.Excluded, want)
	}
}

func TestRankNextDoorEmptyAnswersAreNotNil(t *testing.T) {
	got := yardplan.RankNextDoor(nil, freeTime120, t0)
	if got.Rows == nil || got.Excluded == nil || len(got.Rows) != 0 || len(got.Excluded) != 0 {
		t.Fatalf("empty ranking = %+v, want empty non-nil slices", got)
	}
}

func TestRankNextDoorRowCarriesTheFacts(t *testing.T) {
	w := waiting("A", 45)
	w.Kind = shared.KindReefer
	w.NeedsTemperatureControl = true
	got := yardplan.RankNextDoor([]yardplan.Waiting{w}, freeTime120, t0)
	r := got.Rows[0]
	if r.TrailerID != "A" || r.UnitNumber != "U-A" || r.Kind != shared.KindReefer || r.DwellMinutes != 45 || r.Rank != 1 {
		t.Fatalf("row = %+v", r)
	}
	if !r.ArrivedAt.Equal(arrived(45)) {
		t.Errorf("arrivedAt = %v", r.ArrivedAt)
	}
}

// Property: whatever order the facts arrive in, the answer is the same; every
// trailer is either ranked or excluded exactly once; ranks are 1..n; no held
// trailer is ranked; consecutive rows never break the documented order.
func TestRankNextDoorProperties(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	kinds := shared.TrailerKinds
	clock := yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{shared.KindDryVan: 180, shared.KindReefer: 90}}
	for round := 0; round < 200; round++ {
		n := 1 + rng.IntN(12)
		in := make([]yardplan.Waiting, 0, n)
		for i := 0; i < n; i++ {
			w := waiting(string(rune('a'+i)), rng.IntN(4)*45)
			w.Kind = kinds[rng.IntN(len(kinds))]
			w.NeedsTemperatureControl = rng.IntN(4) == 0
			if rng.IntN(5) == 0 {
				w.HazmatClass = "3"
			}
			if rng.IntN(6) == 0 {
				w.Hold = "QUALITY"
			}
			w.OpenMove = rng.IntN(7) == 0
			in = append(in, w)
		}
		if round%2 == 0 {
			clock.FreeTimeMinutes = 100
		} else {
			clock.FreeTimeMinutes = 0
		}
		base := yardplan.RankNextDoor(in, clock, t0)
		shuffled := slices.Clone(in)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		again := yardplan.RankNextDoor(shuffled, clock, t0)
		if !equalRanking(base, again) {
			t.Fatalf("round %d: a different input order changed the answer:\n%+v\n%+v", round, base, again)
		}
		checkRankingInvariants(t, round, in, base)
	}
}

func equalRanking(a, b yardplan.NextDoor) bool {
	if len(a.Rows) != len(b.Rows) || len(a.Excluded) != len(b.Excluded) {
		return false
	}
	for i := range a.Rows {
		x, y := a.Rows[i], b.Rows[i]
		if x.TrailerID != y.TrailerID || x.Rank != y.Rank || x.Reason != y.Reason || x.DwellMinutes != y.DwellMinutes {
			return false
		}
	}
	return slices.Equal(a.Excluded, b.Excluded)
}

func checkRankingInvariants(t *testing.T, round int, in []yardplan.Waiting, got yardplan.NextDoor) {
	t.Helper()
	if len(got.Rows)+len(got.Excluded) != len(in) {
		t.Fatalf("round %d: %d ranked + %d excluded != %d trailers", round, len(got.Rows), len(got.Excluded), len(in))
	}
	held := map[string]bool{}
	for _, w := range in {
		if w.Hold != "" || w.OpenMove {
			held[w.TrailerID] = true
		}
	}
	seen := map[string]bool{}
	for i, r := range got.Rows {
		if r.Rank != i+1 || held[r.TrailerID] || seen[r.TrailerID] {
			t.Fatalf("round %d: bad row %d: %+v", round, i, r)
		}
		seen[r.TrailerID] = true
		if i > 0 && !rowBefore(got.Rows[i-1], r) {
			t.Fatalf("round %d: rows %d and %d break the order:\n%+v\n%+v", round, i-1, i, got.Rows[i-1], r)
		}
	}
	for _, e := range got.Excluded {
		if !held[e.TrailerID] || seen[e.TrailerID] {
			t.Fatalf("round %d: bad exclusion %+v", round, e)
		}
		seen[e.TrailerID] = true
	}
}

// rowBefore is the documented order, written independently of the implementation.
func rowBefore(a, b yardplan.Row) bool {
	aKnown, bKnown := a.RemainingMinutes != nil, b.RemainingMinutes != nil
	if aKnown != bKnown {
		return aKnown
	}
	if aKnown && *a.RemainingMinutes != *b.RemainingMinutes {
		return *a.RemainingMinutes < *b.RemainingMinutes
	}
	if a.DwellMinutes != b.DwellMinutes {
		return a.DwellMinutes > b.DwellMinutes
	}
	weight := map[yardplan.Constraint]int{yardplan.ConstraintHazmat: 2, yardplan.ConstraintReefer: 1, yardplan.ConstraintNone: 0}
	if weight[a.Constraint] != weight[b.Constraint] {
		return weight[a.Constraint] > weight[b.Constraint]
	}
	return a.TrailerID < b.TrailerID
}
