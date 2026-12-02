package yardplan_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
)

func openVisit(id string, minutes int, kinds ...shared.TrailerKind) yardplan.OpenVisit {
	return yardplan.OpenVisit{VisitID: id, ArrivedAt: arrived(minutes), TrailerIDs: []string{"trl-" + id}, Kinds: kinds}
}

func gapIDs(gaps []yardplan.VisitGap) []string {
	out := make([]string, 0, len(gaps))
	for _, g := range gaps {
		out = append(out, g.VisitID)
	}
	return out
}

func TestVisitLimit(t *testing.T) {
	dry, reefer, flat := shared.KindDryVan, shared.KindReefer, shared.KindFlatbed
	thresholds := map[shared.TrailerKind]int64{dry: 240, reefer: 120}
	cases := []struct {
		name       string
		clock      yardplan.Clock
		kinds      []shared.TrailerKind
		want       int64
		wantSource yardplan.LimitSource
		wantOK     bool
	}{
		{"free time rules when declared", yardplan.Clock{FreeTimeMinutes: 90, DwellThresholdMinutes: thresholds}, []shared.TrailerKind{dry}, 90, yardplan.LimitFreeTime, true},
		{"free time needs no trailer", yardplan.Clock{FreeTimeMinutes: 90}, nil, 90, yardplan.LimitFreeTime, true},
		{"one kind threshold", yardplan.Clock{DwellThresholdMinutes: thresholds}, []shared.TrailerKind{reefer}, 120, yardplan.LimitDwellThreshold, true},
		{"the longest threshold of the kinds the visit brought", yardplan.Clock{DwellThresholdMinutes: thresholds}, []shared.TrailerKind{reefer, dry}, 240, yardplan.LimitDwellThreshold, true},
		{"a kind with no threshold does not lower it", yardplan.Clock{DwellThresholdMinutes: thresholds}, []shared.TrailerKind{flat, reefer}, 120, yardplan.LimitDwellThreshold, true},
		{"only kinds with no threshold", yardplan.Clock{DwellThresholdMinutes: thresholds}, []shared.TrailerKind{flat}, 0, "", false},
		{"no trailer and no free time", yardplan.Clock{DwellThresholdMinutes: thresholds}, nil, 0, "", false},
		{"nothing declared", yardplan.Clock{}, []shared.TrailerKind{dry}, 0, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, source, ok := yardplan.VisitLimit(tc.clock, tc.kinds)
			if got != tc.want || source != tc.wantSource || ok != tc.wantOK {
				t.Fatalf("VisitLimit = %d, %q, %v; want %d, %q, %v", got, source, ok, tc.want, tc.wantSource, tc.wantOK)
			}
		})
	}
}

func TestFindMissingCheckOutsListsVisitsPastThePolicyTime(t *testing.T) {
	clock := yardplan.Clock{FreeTimeMinutes: 120}
	visits := []yardplan.OpenVisit{
		openVisit("v-inside", 119),
		openVisit("v-edge", 120),
		openVisit("v-one-over", 121),
		openVisit("v-long", 600),
		openVisit("v-longer", 900),
	}
	got := yardplan.FindMissingCheckOuts(visits, clock, t0)
	if want := []string{"v-longer", "v-long", "v-one-over"}; !slices.Equal(gapIDs(got.Gaps), want) {
		t.Fatalf("gaps = %v, want %v", gapIDs(got.Gaps), want)
	}
	g := got.Gaps[2]
	if g.MinutesOnSite != 121 || g.LimitMinutes != 120 || g.OverMinutes != 1 || g.LimitSource != yardplan.LimitFreeTime || g.Code != yardplan.GapCheckOutMissing {
		t.Fatalf("gap = %+v", g)
	}
	if !g.ArrivedAt.Equal(arrived(121)) || !slices.Equal(g.TrailerIDs, []string{"trl-v-one-over"}) {
		t.Fatalf("evidence = %+v", g)
	}
	if len(got.Unjudged) != 0 {
		t.Fatalf("unjudged = %v", got.Unjudged)
	}
}

func TestFindMissingCheckOutsTiesGoByVisitID(t *testing.T) {
	got := yardplan.FindMissingCheckOuts([]yardplan.OpenVisit{openVisit("b", 300), openVisit("c", 300), openVisit("a", 300)}, yardplan.Clock{FreeTimeMinutes: 60}, t0)
	if want := []string{"a", "b", "c"}; !slices.Equal(gapIDs(got.Gaps), want) {
		t.Fatalf("gaps = %v, want %v", gapIDs(got.Gaps), want)
	}
}

func TestFindMissingCheckOutsFallsBackToTheDwellThresholdAndSaysSo(t *testing.T) {
	clock := yardplan.Clock{DwellThresholdMinutes: map[shared.TrailerKind]int64{shared.KindDryVan: 100}}
	got := yardplan.FindMissingCheckOuts([]yardplan.OpenVisit{
		openVisit("late", 150, shared.KindDryVan),
		openVisit("fine", 90, shared.KindDryVan),
		openVisit("no-threshold", 5000, shared.KindFlatbed),
		openVisit("bobtail", 5000),
	}, clock, t0)
	if want := []string{"late"}; !slices.Equal(gapIDs(got.Gaps), want) {
		t.Fatalf("gaps = %v", gapIDs(got.Gaps))
	}
	if g := got.Gaps[0]; g.LimitSource != yardplan.LimitDwellThreshold || g.LimitMinutes != 100 || g.OverMinutes != 50 {
		t.Fatalf("gap = %+v", g)
	}
	if want := []string{"bobtail", "no-threshold"}; !slices.Equal(got.Unjudged, want) {
		t.Fatalf("unjudged = %v, want %v (visits the policy cannot judge are named, never silently dropped)", got.Unjudged, want)
	}
}

func TestFindMissingCheckOutsEmptyAnswersAreNotNil(t *testing.T) {
	got := yardplan.FindMissingCheckOuts(nil, yardplan.Clock{}, t0)
	if got.Gaps == nil || got.Unjudged == nil {
		t.Fatalf("got %+v, want empty non-nil slices", got)
	}
}

func sighting(check, unit, loc string, minutesAgo int) yardplan.Sighting {
	return yardplan.Sighting{YardCheckID: check, ClosedAt: t0.Add(-time.Duration(minutesAgo) * time.Minute), LocationCode: loc, UnitNumber: unit}
}

func TestFindUnseenOnBoard(t *testing.T) {
	sightings := []yardplan.Sighting{
		sighting("chk-1", "U-ON-BOARD", "Y01", 30),
		sighting("chk-1", "U-ABSENT-A", "Y02", 30),
		sighting("chk-2", "U-ABSENT-B", "Y03", 10),
		sighting("chk-2", "", "Y04", 10),
	}
	got := yardplan.FindUnseenOnBoard(sightings, []string{"U-ON-BOARD", "U-OTHER"})
	if len(got) != 2 {
		t.Fatalf("unseen = %+v", got)
	}
	// Newest sighting first, then unit number.
	a, b := got[0], got[1]
	if a.UnitNumber != "U-ABSENT-B" || a.YardCheckID != "chk-2" || a.LocationCode != "Y03" || !a.SeenAt.Equal(t0.Add(-10*time.Minute)) || a.Code != yardplan.GapSeenAbsentFromBoard {
		t.Errorf("first = %+v", a)
	}
	if b.UnitNumber != "U-ABSENT-A" || b.YardCheckID != "chk-1" || b.LocationCode != "Y02" {
		t.Errorf("second = %+v", b)
	}
}

func TestFindUnseenOnBoardKeepsTheLatestSightingOfAUnit(t *testing.T) {
	got := yardplan.FindUnseenOnBoard([]yardplan.Sighting{
		sighting("chk-old", "U-1", "Y01", 500),
		sighting("chk-new", "U-1", "Y09", 20),
		sighting("chk-mid", "U-1", "Y05", 100),
	}, nil)
	if len(got) != 1 || got[0].YardCheckID != "chk-new" || got[0].LocationCode != "Y09" {
		t.Fatalf("unseen = %+v, want one row from chk-new", got)
	}
	// The same instant: the smaller check id wins, so the answer does not depend on input order.
	got = yardplan.FindUnseenOnBoard([]yardplan.Sighting{sighting("chk-b", "U-1", "Y02", 5), sighting("chk-a", "U-1", "Y01", 5)}, nil)
	if len(got) != 1 || got[0].YardCheckID != "chk-a" {
		t.Fatalf("tie = %+v, want chk-a", got)
	}
}

func TestFindUnseenOnBoardOrdersSameInstantByUnit(t *testing.T) {
	got := yardplan.FindUnseenOnBoard([]yardplan.Sighting{sighting("c", "U-3", "Y1", 5), sighting("c", "U-1", "Y2", 5), sighting("c", "U-2", "Y3", 5)}, nil)
	units := []string{got[0].UnitNumber, got[1].UnitNumber, got[2].UnitNumber}
	if !slices.Equal(units, []string{"U-1", "U-2", "U-3"}) {
		t.Fatalf("units = %v", units)
	}
}

func TestFindUnseenOnBoardEmptyAnswerIsNotNil(t *testing.T) {
	if got := yardplan.FindUnseenOnBoard(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

// Property: input order never changes the answers.
func TestGapsAreOrderIndependent(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 5))
	clock := yardplan.Clock{FreeTimeMinutes: 100}
	for round := 0; round < 100; round++ {
		var visits []yardplan.OpenVisit
		var sightings []yardplan.Sighting
		for i := 0; i < 1+rng.IntN(10); i++ {
			visits = append(visits, openVisit(string(rune('a'+i)), rng.IntN(5)*60))
			sightings = append(sightings, sighting(string(rune('p'+rng.IntN(3))), string(rune('A'+rng.IntN(4))), "Y", rng.IntN(4)*10))
		}
		wantV := yardplan.FindMissingCheckOuts(visits, clock, t0)
		wantS := yardplan.FindUnseenOnBoard(sightings, nil)
		rng.Shuffle(len(visits), func(i, j int) { visits[i], visits[j] = visits[j], visits[i] })
		rng.Shuffle(len(sightings), func(i, j int) { sightings[i], sightings[j] = sightings[j], sightings[i] })
		gotV := yardplan.FindMissingCheckOuts(visits, clock, t0)
		gotS := yardplan.FindUnseenOnBoard(sightings, nil)
		if !slices.Equal(gapIDs(wantV.Gaps), gapIDs(gotV.Gaps)) || !slices.Equal(wantV.Unjudged, gotV.Unjudged) {
			t.Fatalf("round %d: visit gaps depend on input order", round)
		}
		if len(wantS) != len(gotS) {
			t.Fatalf("round %d: unseen count depends on input order", round)
		}
		for i := range wantS {
			if wantS[i] != gotS[i] {
				t.Fatalf("round %d: unseen %d differs: %+v vs %+v", round, i, wantS[i], gotS[i])
			}
		}
	}
}
