package trailer_test

import (
	"sort"
	"testing"
)

// modelCoverage counts, across one rapid.Check run, which actions of a model-based test ran,
// which outcomes they produced and which model states were reached ("test your generators",
// Hughes section 4). A model test that never reaches the interesting states passes without
// testing anything. A nil *modelCoverage counts nothing, so the plain property and its
// coverage twin share one harness. The trailer model drives its own step loop, so this copy
// has no repeat helper.
type modelCoverage struct {
	declared map[string]bool
	actions  map[string]int
	states   map[string]int
}

func newModelCoverage() *modelCoverage {
	return &modelCoverage{declared: map[string]bool{}, actions: map[string]int{}, states: map[string]int{}}
}

// hit records one outcome label (e.g. "checkout-refused-seal").
func (c *modelCoverage) hit(label string) {
	if c != nil {
		c.actions[label]++
	}
}

// require fails unless every declared action ran, every outcome label in outcomes was hit
// and every state in states was reached.
func (c *modelCoverage) require(t *testing.T, outcomes []string, states ...string) {
	t.Helper()
	var missing []string
	for name := range c.declared {
		if c.actions[name] == 0 {
			missing = append(missing, "action "+name)
		}
	}
	for _, o := range outcomes {
		if c.actions[o] == 0 {
			missing = append(missing, "outcome "+o)
		}
	}
	for _, s := range states {
		if c.states[s] == 0 {
			missing = append(missing, "state "+s)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("generator never reached %v (actions %v, states %v)", missing, c.actions, c.states)
	}
}
