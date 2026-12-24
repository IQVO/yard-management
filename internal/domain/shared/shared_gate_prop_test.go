package shared_test

import (
	"strings"
	"testing"
	"unicode"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// TestGateClassesProp: a gate is valid exactly when it is one of the four gates, and gated (a
// site policy can require an inspection there) exactly when it is one of the three in front of an
// activity; ON_DEMAND is valid but never gated; anything else is neither.
func TestGateClassesProp(t *testing.T) {
	gated := map[shared.Gate]bool{shared.GatePreDock: true, shared.GatePreLoad: true, shared.GatePreDeparture: true}
	rapid.Check(t, func(rt *rapid.T) {
		g := rapid.SampledFrom([]shared.Gate{
			shared.GatePreDock, shared.GatePreLoad, shared.GatePreDeparture, shared.GateOnDemand, "", "pre_dock", "PRE_DOCK ", "AT_LUNCH",
		}).Draw(rt, "gate")
		if g.Gated() != gated[g] || g.Valid() != (gated[g] || g == shared.GateOnDemand) {
			rt.Fatalf("%q: Gated=%v Valid=%v", g, g.Gated(), g.Valid())
		}
	})
}

// TestIsBlankProp: IsBlank is a reference oracle's "nothing left once Unicode white space is
// trimmed", for any string.
func TestIsBlankProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		s := rapid.OneOf(rapid.String(), rapid.SampledFrom([]string{"", " ", "\t\n", "\u00a0", "\u2003x", " a "})).Draw(rt, "s")
		if want := strings.TrimFunc(s, unicode.IsSpace) == ""; shared.IsBlank(s) != want {
			rt.Fatalf("IsBlank(%q) = %v, want %v", s, shared.IsBlank(s), want)
		}
	})
}
