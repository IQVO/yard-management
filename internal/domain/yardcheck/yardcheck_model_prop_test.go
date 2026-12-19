package yardcheck_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardcheck"
)

// ycExpected is the yard the model records while the check is walked: four occupied places.
var ycExpected = []yardcheck.Expected{
	{LocationCode: "L1", TrailerID: "trl-1", UnitNumber: "U1"}, {LocationCode: "L2", TrailerID: "trl-2", UnitNumber: "U2"},
	{LocationCode: "L3", TrailerID: "trl-3", UnitNumber: "U3"}, {LocationCode: "D1", TrailerID: "trl-4", UnitNumber: "U4"},
}

// ycModel is the independent model of one yard check: its state, the observations in the
// order they were recorded, the version and when it opened and closed.
type ycModel struct {
	id, site     string
	state        yardcheck.State
	observations []yardcheck.Observation
	opened       time.Time
	closed       time.Time
	version      int64
}

type ycHarness struct {
	cov   *modelCoverage
	c     *yardcheck.Check
	m     ycModel
	clock time.Time
	seq   int
}

func (h *ycHarness) now() time.Time {
	h.clock = h.clock.Add(3 * time.Minute)
	return h.clock
}

func (h *ycHarness) state() string {
	if h.c == nil {
		return "NONE"
	}
	return string(h.m.state)
}

// Open starts following a fresh check; ids and the site are required, at most 64 characters.
func (h *ycHarness) Open(t *rapid.T) {
	h.seq++
	id := rapid.SampledFrom([]string{"yck-" + string(rune('a'+h.seq%26)), "", " ", strings.Repeat("y", 64), strings.Repeat("y", 65)}).Draw(t, "id")
	site := rapid.SampledFrom([]string{"WH1", "WH1", "", "s\x00"}).Draw(t, "site")
	at := h.now()
	if rapid.IntRange(0, 9).Draw(t, "noTime") == 0 {
		at = time.Time{}
	}
	c, err := yardcheck.OpenYardCheck(id, site, at)
	if strings.TrimSpace(id) == "" || len(id) > 64 || site != "WH1" || at.IsZero() {
		h.cov.hit("open-refused")
		if !errors.Is(err, shared.ErrValidation) || c != nil {
			t.Fatalf("OpenYardCheck(%q, %q, %v) = (%v, %v), want a validation error", id, site, at, c, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("OpenYardCheck: %v", err)
	}
	h.cov.hit("open")
	if evs := c.PullEvents(); len(evs) != 0 {
		t.Fatalf("OpenYardCheck raised %d events, want none", len(evs))
	}
	h.c, h.m = c, ycModel{id: id, site: site, state: yardcheck.Open, observations: []yardcheck.Observation{}, opened: at, version: 1}
}

func (h *ycHarness) need(t *rapid.T) {
	if h.c == nil {
		t.Skip("no check open yet")
	}
}

func (h *ycHarness) refused(t *rapid.T, what string, err, want error, before yardcheck.Snapshot) {
	if !errors.Is(err, want) {
		t.Fatalf("%s in %s: %v, the model predicts %v", what, h.m.state, err, want)
	}
	if evs := h.c.PullEvents(); len(evs) != 0 || !reflect.DeepEqual(before, h.c.Snapshot()) {
		t.Fatalf("%s refused (%v) but changed the check or raised %d events", what, err, len(evs))
	}
}

// RecordObservation records what was found at a location, at most once per location.
func (h *ycHarness) RecordObservation(t *rapid.T) {
	h.need(t)
	loc := rapid.SampledFrom([]string{"L1", "L2", "L3", "D1", "L9", "", " ", strings.Repeat("l", 128), strings.Repeat("l", 129)}).Draw(t, "location")
	unit := rapid.SampledFrom([]string{"", "U1", "U2", "U3", "U4", "U-X", strings.Repeat("u", 64), strings.Repeat("u", 65), "u\x00"}).Draw(t, "unit")
	var want error
	label := "observe"
	switch {
	case h.m.state != yardcheck.Open:
		want, label = shared.ErrIllegalTransition, "observe-illegal"
	case strings.TrimSpace(loc) == "" || len(loc) > 128 || len(unit) > 64 || strings.ContainsRune(unit, 0):
		want, label = shared.ErrValidation, "observe-invalid"
	case h.observed(loc):
		want, label = yardcheck.ErrLocationAlreadyObserved, "observe-twice"
	}
	before := h.c.Snapshot()
	err := h.c.RecordObservation(loc, unit)
	if want != nil {
		h.cov.hit(label)
		h.refused(t, "RecordObservation", err, want, before)
		return
	}
	if err != nil {
		t.Fatalf("RecordObservation(%q, %q): %v, the model accepts it", loc, unit, err)
	}
	h.cov.hit("observe")
	if evs := h.c.PullEvents(); len(evs) != 0 {
		t.Fatalf("RecordObservation raised %d events, want none", len(evs))
	}
	h.m.observations = append(h.m.observations, yardcheck.Observation{LocationCode: loc, UnitNumber: unit})
	h.m.version++
}

func (h *ycHarness) observed(loc string) bool {
	for _, o := range h.m.observations {
		if o.LocationCode == loc {
			return true
		}
	}
	return false
}

// Close reconciles the walk with the yard and raises YardCheckClosed once.
func (h *ycHarness) Close(t *rapid.T) {
	h.need(t)
	now, before := h.now(), h.c.Snapshot()
	err := h.c.Close(ycExpected, now)
	if h.m.state != yardcheck.Open {
		h.cov.hit("close-illegal")
		h.refused(t, "Close", err, shared.ErrIllegalTransition, before)
		return
	}
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	h.cov.hit("close")
	// The reconciliation itself has its own definitional properties (yardcheck_prop_test.go);
	// here the aggregate must reconcile exactly the observations it recorded, in their order.
	want := yardcheck.Reconcile(h.m.observations, ycExpected)
	if len(h.m.observations) == len(ycExpected) && ycPerfect(h.m.observations) && len(want) != 0 {
		t.Fatalf("a perfect walk reported %v", want)
	}
	list := make([]yardcheck.ClosedDiscrepancy, 0, len(want))
	for _, d := range want {
		list = append(list, yardcheck.ClosedDiscrepancy{Kind: d.Kind, LocationCode: d.LocationCode, TrailerID: ycOpt(d.TrailerID), UnitNumber: ycOpt(d.UnitNumber)})
	}
	wantEv := yardcheck.YardCheckClosed{
		Header: shared.NewHeader("yardcheck", "YardCheckClosed", h.m.id, now), YardCheckID: h.m.id, SiteID: h.m.site,
		ClosedAt: now.UTC().Format(time.RFC3339), Discrepancies: list,
	}
	if evs := h.c.PullEvents(); !reflect.DeepEqual(evs, []shared.Event{wantEv}) {
		t.Fatalf("Close raised %+v, the model predicts %+v", evs, wantEv)
	}
	if s := h.c.Snapshot(); !reflect.DeepEqual(s.Discrepancies, append([]yardcheck.Discrepancy{}, want...)) {
		t.Fatalf("stored discrepancies %+v, want %+v", s.Discrepancies, want)
	}
	h.m.state, h.m.closed, h.m.version = yardcheck.Closed, now, h.m.version+1
}

func ycPerfect(obs []yardcheck.Observation) bool {
	for _, o := range obs {
		found := false
		for _, e := range ycExpected {
			found = found || (e.LocationCode == o.LocationCode && e.UnitNumber == o.UnitNumber)
		}
		if !found {
			return false
		}
	}
	return true
}

func ycOpt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Advance walks the yard perfectly (the next expected place with its unit) so long walks and
// a clean close are reached.
func (h *ycHarness) Advance(t *rapid.T) {
	if h.c == nil || h.m.state != yardcheck.Open {
		h.Open(t)
		return
	}
	for _, e := range ycExpected {
		if !h.observed(e.LocationCode) {
			if err := h.c.RecordObservation(e.LocationCode, e.UnitNumber); err != nil {
				t.Fatalf("RecordObservation(%q, %q) on an open check: %v", e.LocationCode, e.UnitNumber, err)
			}
			h.cov.hit("observe")
			h.m.observations = append(h.m.observations, yardcheck.Observation{LocationCode: e.LocationCode, UnitNumber: e.UnitNumber})
			h.m.version++
			return
		}
	}
	h.Close(t)
}

// check: the check reads as the model and its persisted form restores to the same check.
func (h *ycHarness) check(t *rapid.T) {
	if h.c == nil {
		return
	}
	c, m := h.c, h.m
	s := c.Snapshot()
	if c.ID() != m.id || c.SiteID() != m.site || c.State() != m.state || c.Version() != m.version || !reflect.DeepEqual(s.Observations, m.observations) ||
		!s.OpenedAt.Equal(m.opened) || !s.ClosedAt.Equal(m.closed) {
		t.Fatalf("check %+v, model %+v", s, m)
	}
	if m.state == yardcheck.Open && len(s.Discrepancies) != 0 {
		t.Fatalf("an OPEN check holds discrepancies %v", s.Discrepancies)
	}
	back, err := yardcheck.Restore(s)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a check the commands produced: %v\n%+v", err, s)
	}
	if !reflect.DeepEqual(back.Snapshot(), s) {
		t.Fatalf("Snapshot/Restore round trip changed the check:\n%+v\n%+v", s, back.Snapshot())
	}
}

func runYardCheckModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		h := &ycHarness{cov: cov, clock: t0}
		cov.repeat(rt, map[string]func(*rapid.T){
			"open": h.Open, "observe": h.RecordObservation, "close": h.Close, "advance": h.Advance,
		}, h.check, h.state)
	})
}

// TestYardCheckModelProp: random open / observe / close sequences, legal and illegal for the
// current state, agree with the model: each refusal is the documented error and changes
// nothing, observations are kept in walk order, closing reports exactly the reconciliation of
// what was recorded, once, and every reachable check survives Snapshot/Restore.
func TestYardCheckModelProp(t *testing.T) { runYardCheckModel(t, nil) }

// TestYardCheckModelPropCoverage: the generators reach every outcome and both states.
func TestYardCheckModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runYardCheckModel(t, cov)
	cov.require(t, []string{
		"open", "open-refused", "observe", "observe-illegal", "observe-invalid", "observe-twice", "close", "close-illegal",
	}, string(yardcheck.Open), string(yardcheck.Closed))
}
