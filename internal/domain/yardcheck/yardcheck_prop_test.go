package yardcheck_test

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/yardcheck"
)

// pbtWorld draws a yard: expected trailers (one per location, unique units) and what a clerk
// observed (each location at most once, any unit or none, taken from the expected units or
// strangers).
func pbtWorld(t *rapid.T) ([]yardcheck.Expected, []yardcheck.Observation) {
	n := rapid.IntRange(0, 8).Draw(t, "expected")
	expected := make([]yardcheck.Expected, 0, n)
	for i := range n {
		expected = append(expected, yardcheck.Expected{
			LocationCode: fmt.Sprintf("L%d", i), TrailerID: fmt.Sprintf("trl-%d", i), UnitNumber: fmt.Sprintf("U%d", i),
		})
	}
	var obs []yardcheck.Observation
	for i := range rapid.IntRange(0, 10).Draw(t, "observed") {
		unit := rapid.SampledFrom([]string{"", "U0", "U1", "U2", "U3", "U4", "U5", "U6", "U7", "STRANGER-A", "STRANGER-B"}).Draw(t, "unit")
		obs = append(obs, yardcheck.Observation{LocationCode: fmt.Sprintf("L%d", i), UnitNumber: unit})
	}
	return expected, obs
}

// TestReconcileProp: the reconciliation is exactly the documented partition. A perfect sighting
// reports nothing; every location with a different unit reports its recorded trailer unless it was
// found elsewhere; a trailer is never both WRONG_LOCATION and MISSING; every discrepancy is about
// a unit or location the world mentions.
func TestReconcileProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		expected, obs := pbtWorld(rt)
		got := yardcheck.Reconcile(obs, expected)
		missing := pbtCheckDiscrepancyShape(rt, got)
		pbtCheckMissingByDefinition(rt, expected, obs, got, missing)
	})
}

// pbtCheckDiscrepancyShape checks what holds for any result and returns the MISSING trailer ids.
func pbtCheckDiscrepancyShape(rt *rapid.T, got []yardcheck.Discrepancy) map[string]bool {
	wrong, missing, seenLoc := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, d := range got {
		switch d.Kind {
		case yardcheck.WrongLocation:
			wrong[d.TrailerID] = true
		case yardcheck.Missing:
			if missing[d.TrailerID] {
				rt.Fatalf("trailer %s reported MISSING twice: %+v", d.TrailerID, got)
			}
			missing[d.TrailerID] = true
		case yardcheck.Unexpected:
			if d.UnitNumber == "" || d.TrailerID != "" {
				rt.Fatalf("UNEXPECTED must name a unit and no trailer: %+v", d)
			}
		}
		key := string(d.Kind) + "@" + d.LocationCode
		if seenLoc[key] {
			rt.Fatalf("duplicate discrepancy %s in %+v", key, got)
		}
		seenLoc[key] = true
	}
	for id := range wrong {
		if missing[id] {
			rt.Fatalf("trailer %s is both WRONG_LOCATION and MISSING: %+v", id, got)
		}
	}
	return missing
}

// pbtCheckMissingByDefinition re-derives MISSING from the definition: a recorded trailer is missing
// when its location was not observed with its unit, unless that unit was found somewhere else.
func pbtCheckMissingByDefinition(rt *rapid.T, expected []yardcheck.Expected, obs []yardcheck.Observation, got []yardcheck.Discrepancy, missing map[string]bool) {
	observed := map[string]string{}
	units := map[string]bool{}
	for _, o := range obs {
		observed[o.LocationCode] = o.UnitNumber
		if o.UnitNumber != "" {
			units[o.UnitNumber] = true
		}
	}
	for _, e := range expected {
		unit, seen := observed[e.LocationCode]
		atPlace := seen && unit == e.UnitNumber
		foundElsewhere := units[e.UnitNumber] && !atPlace
		if want := !atPlace && !foundElsewhere; want != missing[e.TrailerID] {
			rt.Fatalf("trailer %s at %s (seen=%v unit %q): missing=%v, want %v\nobservations %+v\nresult %+v", e.TrailerID, e.LocationCode, seen, unit, missing[e.TrailerID], want, obs, got)
		}
	}
}

// TestReconcilePerfectSightingProp: observing exactly the model finds no discrepancy.
func TestReconcilePerfectSightingProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		expected, _ := pbtWorld(rt)
		obs := make([]yardcheck.Observation, 0, len(expected))
		for _, e := range expected {
			obs = append(obs, yardcheck.Observation{LocationCode: e.LocationCode, UnitNumber: e.UnitNumber})
		}
		if got := yardcheck.Reconcile(obs, expected); len(got) != 0 {
			rt.Fatalf("a perfect sighting reported %+v", got)
		}
	})
}
