package yardmove_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
)

// pbtMoveModel is the independent model of a move: its state, its lease holder and the lease end.
type pbtMoveModel struct {
	state   yardmove.State
	holder  string
	expires time.Time
}

// pbtMoveHarness fires random commands at one move (hostler or visiting driver) and checks each
// outcome against the model: refusals change nothing, the lease is held by one hostler at a
// time, closed moves never reopen.
type pbtMoveHarness struct {
	mv     *yardmove.Move
	m      pbtMoveModel
	driver bool
	clock  int
	last   int64
}

func newPBTMoveHarness(t *rapid.T) *pbtMoveHarness {
	in := hostlerInput()
	driver := rapid.Bool().Draw(t, "driver")
	if driver {
		in = driverInput()
	}
	mv, err := yardmove.Request(in)
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	h := &pbtMoveHarness{mv: mv, driver: driver, last: mv.Version()}
	h.m.state = yardmove.Requested
	if driver {
		h.m.state = yardmove.Claimed
	}
	return h
}

func (h *pbtMoveHarness) now() time.Time {
	h.clock += 30 * (1 + h.clock%4)
	return at(h.clock)
}

func (h *pbtMoveHarness) run(t *rapid.T, name string, want bool, cmd func() error, next func(*pbtMoveModel)) {
	before := h.mv.Snapshot()
	h.mv.PullEvents()
	err := cmd()
	events := h.mv.PullEvents()
	if (err == nil) != want {
		t.Fatalf("%s on %+v (driver=%v): error %v, the model predicts accepted=%v", name, h.m, h.driver, err, want)
	}
	if err != nil {
		if !reflect.DeepEqual(before, h.mv.Snapshot()) || len(events) != 0 {
			t.Fatalf("%s refused (%v) but changed the move or raised %d event(s)", name, err, len(events))
		}
		return
	}
	if len(events) != 1 || h.mv.Version() != before.Version+1 {
		t.Fatalf("%s accepted: %d event(s), version %d -> %d, want one event and +1", name, len(events), before.Version, h.mv.Version())
	}
	next(&h.m)
}

func (h *pbtMoveHarness) claim(t *rapid.T) {
	hostler := rapid.SampledFrom([]string{"h-1", "h-2", "", "  ", strings.Repeat("x", 65)}).Draw(t, "hostler")
	lease := rapid.SampledFrom([]time.Duration{-time.Minute, 0, time.Minute, 5 * time.Minute}).Draw(t, "lease")
	now := h.now()
	ok := h.m.state == yardmove.Requested && !h.driver && !shared.IsBlank(hostler) && len(hostler) <= 64 && lease > 0
	h.run(t, "Claim", ok, func() error { return h.mv.Claim(hostler, now, lease) }, func(m *pbtMoveModel) {
		m.state, m.holder, m.expires = yardmove.Claimed, hostler, now.Add(lease)
	})
}

func (h *pbtMoveHarness) expire(t *rapid.T) {
	now := h.now()
	if rapid.Bool().Draw(t, "atLease") && !h.m.expires.IsZero() {
		now = h.m.expires
	}
	ok := h.m.state == yardmove.Claimed && !h.driver && !now.Before(h.m.expires)
	h.run(t, "ExpireLease", ok, func() error { return h.mv.ExpireLease(now) }, func(m *pbtMoveModel) {
		m.state, m.holder, m.expires = yardmove.Requested, "", time.Time{}
	})
}

func (h *pbtMoveHarness) complete(t *rapid.T) {
	caller := rapid.SampledFrom([]string{h.m.holder, "h-1", "h-2", ""}).Draw(t, "caller")
	to := hostlerInput().To
	actual := rapid.SampledFrom([]shared.Location{{}, to, spot2, {Kind: shared.Spot}, {Kind: "LANE", Code: "x"}}).Draw(t, "actual")
	note := rapid.SampledFrom([]string{"", "  ", "blocked", strings.Repeat("n", 201)}).Draw(t, "note")
	now := h.now()
	target := actual
	if target.IsZero() {
		target = to
	}
	locOK := (target.Kind == shared.Spot || target.Kind == shared.Door) && !shared.IsBlank(target.Code)
	noteOK := target == to || !shared.IsBlank(note)
	ok := h.m.state == yardmove.Claimed && (h.driver || caller == h.m.holder) && locOK && noteOK && len(note) <= 200
	h.run(t, "Complete", ok, func() error {
		return h.mv.Complete(yardmove.CompleteInput{Hostler: caller, Actual: actual, Note: note, At: now})
	}, func(m *pbtMoveModel) {
		m.state, m.expires = yardmove.Completed, time.Time{}
		if h.mv.Actual() != target {
			t.Fatalf("Complete recorded actual %v, want %v", h.mv.Actual(), target)
		}
	})
}

func (h *pbtMoveHarness) cancel(t *rapid.T) {
	reason := rapid.SampledFrom([]string{"", "gate closed", strings.Repeat("r", 201)}).Draw(t, "reason")
	now := h.now()
	ok := (h.m.state == yardmove.Requested || h.m.state == yardmove.Claimed) && !h.driver && len(reason) <= 200
	h.run(t, "Cancel", ok, func() error { return h.mv.Cancel(reason, now) }, func(m *pbtMoveModel) {
		m.state, m.expires = yardmove.Cancelled, time.Time{}
	})
}

func (h *pbtMoveHarness) check(t *rapid.T) {
	mv := h.mv
	if mv.State() != h.m.state || mv.HostlerRef() != h.m.holder {
		t.Fatalf("aggregate state %s holder %q, model %+v", mv.State(), mv.HostlerRef(), h.m)
	}
	if mv.Open() != (h.m.state == yardmove.Requested || h.m.state == yardmove.Claimed) {
		t.Fatalf("Open() = %v in state %s", mv.Open(), mv.State())
	}
	if mv.Version() < h.last {
		t.Fatalf("version went down: %d -> %d", h.last, mv.Version())
	}
	h.last = mv.Version()
	if !h.driver && mv.LeaseExpired(at(h.clock)) != (h.m.state == yardmove.Claimed && !at(h.clock).Before(h.m.expires)) {
		t.Fatalf("LeaseExpired disagrees with the model at %v (lease ends %v, state %s)", at(h.clock), h.m.expires, h.m.state)
	}
	back, err := yardmove.Restore(mv.Snapshot())
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a live move: %v", err)
	}
	if !reflect.DeepEqual(back.Snapshot(), mv.Snapshot()) {
		t.Fatalf("Snapshot/Restore round trip changed the move")
	}
}

// TestMoveLeaseModelProp: random claim / expire / complete / cancel sequences agree with the
// model; only the lease holder completes a hostler move; terminal moves stay terminal.
func TestMoveLeaseModelProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		h := newPBTMoveHarness(rt)
		rt.Repeat(map[string]func(*rapid.T){
			"claim": h.claim, "expire": h.expire, "complete": h.complete, "cancel": h.cancel, "": h.check,
		})
	})
}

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
