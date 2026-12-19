package standards_test

import (
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/standards"
)

// TestOfIsTotalAndHonestProp: for any event name and variant (decided ones, undecided variants
// of decided events and strangers), Of agrees with a naive scan of the published table: known
// exactly when the table has a row for the event; the semantics of the one row with that event
// and variant, and nothing (never a guess) for a variant the table does not decide. Events lists
// each decided event once, and VariantField names the deciding field exactly for events decided
// per variant.
func TestOfIsTotalAndHonestProp(t *testing.T) {
	table := standards.Decisions()
	var events, variants []string
	for _, d := range table {
		events = append(events, d.Event)
		variants = append(variants, d.Variant)
	}
	events = append(events, "VisitTeleported", "", "visitcheckedin")
	variants = append(variants, "", "LOST", "passed")
	rapid.Check(t, func(rt *rapid.T) {
		event := rapid.SampledFrom(events).Draw(rt, "event")
		variant := rapid.SampledFrom(variants).Draw(rt, "variant")
		want, known, rows, field := scanTable(table, event, variant)
		got, gotKnown := standards.Of(event, variant)
		if gotKnown != known || got != want || rows > 1 {
			rt.Fatalf("Of(%q, %q) = (%+v, %v), the table says (%+v, %v) from %d rows", event, variant, got, gotKnown, want, known, rows)
		}
		if standards.VariantField(event) != field {
			rt.Fatalf("VariantField(%q) = %q, the table says %q", event, standards.VariantField(event), field)
		}
		if got.IsZero() != (got == standards.Semantics{}) {
			rt.Fatalf("IsZero(%+v) = %v", got, got.IsZero())
		}
		if listed := standards.Events(); slices.Contains(listed, event) != known || len(slices.Compact(slices.Sorted(slices.Values(listed)))) != len(listed) {
			rt.Fatalf("Events() = %v: lists %q %v, the table knows it %v, each event once", listed, event, slices.Contains(listed, event), known)
		}
	})
}

// scanTable is the naive reference: a linear scan of the published rows for the event.
func scanTable(table []standards.Decision, event, variant string) (want standards.Semantics, known bool, rows int, field string) {
	for _, d := range table {
		if d.Event != event {
			continue
		}
		known = true
		if d.Field != "" {
			field = d.Field
		}
		if d.Variant == variant {
			want = d.Semantics
			rows++
		}
	}
	return want, known, rows, field
}
