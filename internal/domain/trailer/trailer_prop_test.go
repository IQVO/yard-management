package trailer_test

import (
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
)

// pbtModel is the independent, minimal model of the trailer the harness compares the aggregate
// with after every command: only what the documented rules say, none of the aggregate's code.
type pbtModel struct {
	state      trailer.State
	loc        shared.Location
	work       trailer.DoorWork
	hold       trailer.HoldReason
	securedBy  trailer.SecuringMethod
	origin     shared.Location
	originWork trailer.DoorWork
	load       shared.LoadState
}

// pbtHarness fires random commands, with plausible and implausible arguments, at a trailer and
// checks after each one: the outcome (accepted or refused) is what the model predicts, a refused
// command changes nothing and raises nothing, an accepted one moves the aggregate to the model's
// next state, and the persisted form always restores to the same trailer.
type pbtHarness struct {
	tr    *trailer.Trailer
	m     pbtModel
	clock int
	last  int64
}

var (
	pbtDoor2 = shared.Location{Kind: shared.Door, Code: "WH1-D2"}
	pbtSpot3 = shared.Location{Kind: shared.Spot, Code: "WH1-P3"}
)

func newPBTHarness(t *rapid.T) *pbtHarness {
	tr, err := trailer.RecordArrival(arrival())
	if err != nil {
		t.Fatalf("RecordArrival: %v", err)
	}
	return &pbtHarness{tr: tr, m: pbtModel{state: trailer.InMove, load: shared.LoadLoaded}, last: tr.Version()}
}

func (h *pbtHarness) now() time.Time {
	h.clock += 1 + h.clock%3
	return at(h.clock)
}

// run executes one command, asserts the generic before/after relation and, on acceptance, applies
// next to the model. want is the model's prediction of acceptance.
func (h *pbtHarness) run(t *rapid.T, name string, want bool, cmd func() error, next func(*pbtModel)) {
	before := h.tr.Snapshot()
	h.tr.PullEvents()
	err := cmd()
	events := h.tr.PullEvents()
	if (err == nil) != want {
		t.Fatalf("%s on %+v: error %v, the model predicts accepted=%v", name, h.m, err, want)
	}
	if err != nil {
		if after := h.tr.Snapshot(); !reflect.DeepEqual(before, after) {
			t.Fatalf("%s refused (%v) but changed the trailer:\nbefore %+v\nafter  %+v", name, err, before, after)
		}
		if len(events) != 0 {
			t.Fatalf("%s refused (%v) but raised %d event(s)", name, err, len(events))
		}
		return
	}
	if len(events) > 0 && h.tr.Version() <= before.Version {
		t.Fatalf("%s raised %d event(s) without advancing the version (%d)", name, len(events), before.Version)
	}
	next(&h.m)
}

func (h *pbtHarness) placement(t *rapid.T) (trailer.Placement, bool) {
	target := rapid.SampledFrom([]shared.Location{spot1, spot2, pbtSpot3, door1, pbtDoor2}).Draw(t, "target")
	p := placeAt(target)
	p.OccupiedBy = rapid.SampledFrom([]string{"", "", h.tr.ID(), "other-trailer"}).Draw(t, "occupiedBy")
	p.Closed = rapid.Bool().Draw(t, "closed")
	if rapid.IntRange(0, 9).Draw(t, "inactive") == 0 {
		p.Slot.Active = false
	}
	ok := p.Slot.Active && (p.OccupiedBy == "" || p.OccupiedBy == h.tr.ID())
	if target.Kind == shared.Door {
		ok = ok && !p.Closed && h.m.hold == ""
	}
	return p, ok
}

func (h *pbtHarness) arrive(t *rapid.T) {
	p, ok := h.placement(t)
	now := h.now()
	h.run(t, "ArriveAt", ok && h.m.state == trailer.InMove, func() error { return h.tr.ArriveAt(p, now) }, func(m *pbtModel) {
		m.loc, m.origin, m.originWork = p.Target, shared.Location{}, ""
		if p.Target.Kind == shared.Door {
			m.state, m.work = trailer.Docked, trailer.WorkWaiting
			return
		}
		m.state, m.work = trailer.Parked, ""
	})
}

func (h *pbtHarness) startMoving(t *rapid.T) {
	now := h.now()
	ok := (h.m.state == trailer.Parked || h.m.state == trailer.Docked) && h.m.securedBy == ""
	h.run(t, "StartMoving", ok, func() error { return h.tr.StartMoving(now) }, func(m *pbtModel) {
		m.origin, m.originWork = m.loc, m.work
		m.state, m.loc, m.work = trailer.InMove, shared.Location{}, ""
	})
}

func (h *pbtHarness) returnToOrigin(t *rapid.T) {
	occupant := rapid.SampledFrom([]string{"", h.tr.ID(), "other-trailer"}).Draw(t, "occupant")
	now := h.now()
	ok := h.m.state == trailer.InMove && !h.m.origin.IsZero() && (occupant == "" || occupant == h.tr.ID())
	h.run(t, "ReturnToOrigin", ok, func() error { return h.tr.ReturnToOrigin(occupant, now) }, func(m *pbtModel) {
		m.loc, m.work = m.origin, m.originWork
		if m.loc.Kind == shared.Door {
			m.state = trailer.Docked
			if m.work == "" {
				m.work = trailer.WorkWaiting
			}
		} else {
			m.state, m.work = trailer.Parked, ""
		}
		m.origin, m.originWork = shared.Location{}, ""
	})
}

func (h *pbtHarness) depart(t *rapid.T) {
	now := h.now()
	ok := (h.m.state == trailer.Parked || (h.m.state == trailer.Docked && h.m.work == trailer.WorkDone)) && h.m.securedBy == ""
	h.run(t, "Depart", ok, func() error { return h.tr.Depart("visit-out", now) }, func(m *pbtModel) {
		m.state, m.loc, m.work = trailer.Departed, shared.Location{}, ""
	})
}

func (h *pbtHarness) secure(t *rapid.T) {
	method := rapid.SampledFrom([]trailer.SecuringMethod{trailer.SecuredByRestraint, trailer.SecuredByWheelChock, "", "MAGNET"}).Draw(t, "method")
	now := h.now()
	ok := h.m.state == trailer.Docked && method.Valid() && (h.m.securedBy == "" || h.m.securedBy == method)
	h.run(t, "Secure", ok, func() error { _, err := h.tr.Secure(trailer.Securing{Method: method}, now); return err }, func(m *pbtModel) {
		m.securedBy = method
	})
}

func (h *pbtHarness) releaseSecuring(t *rapid.T) {
	now := h.now()
	ok := h.m.securedBy != "" && h.m.work != trailer.WorkInProgress
	h.run(t, "ReleaseSecuring", ok, func() error { return h.tr.ReleaseSecuring(now) }, func(m *pbtModel) { m.securedBy = "" })
}

func (h *pbtHarness) startDoorWork(t *rapid.T) {
	rule := trailer.DoorWorkRule{RequireSecured: rapid.Bool().Draw(t, "requireSecured")}
	now := h.now()
	ok := h.m.state == trailer.Docked && h.m.work == trailer.WorkWaiting && h.m.hold == "" && (!rule.RequireSecured || h.m.securedBy != "")
	h.run(t, "StartDoorWorkWith", ok, func() error { return h.tr.StartDoorWorkWith(rule, now) }, func(m *pbtModel) { m.work = trailer.WorkInProgress })
}

func (h *pbtHarness) completeDoorWork(t *rapid.T) {
	load := rapid.SampledFrom([]shared.LoadState{shared.LoadEmpty, shared.LoadLoaded, "FULL-ISH"}).Draw(t, "load")
	now := h.now()
	ok := h.m.state == trailer.Docked && h.m.work == trailer.WorkInProgress && load.Valid()
	h.run(t, "CompleteDoorWork", ok, func() error { return h.tr.CompleteDoorWork(load, now) }, func(m *pbtModel) { m.work, m.load = trailer.WorkDone, load })
}

func (h *pbtHarness) placeHold(t *rapid.T) {
	reason := rapid.SampledFrom([]trailer.HoldReason{trailer.HoldDamaged, trailer.HoldSecurity, trailer.HoldQuality, "", "BORED"}).Draw(t, "reason")
	now := h.now()
	ok := h.m.state != trailer.Departed && reason.Valid() && h.m.hold == ""
	h.run(t, "PlaceHold", ok, func() error { return h.tr.PlaceHold(reason, now) }, func(m *pbtModel) { m.hold = reason })
}

func (h *pbtHarness) releaseHold(t *rapid.T) {
	now := h.now()
	h.run(t, "ReleaseHold", h.m.hold != "", func() error { return h.tr.ReleaseHold(now) }, func(m *pbtModel) { m.hold = "" })
}

func (h *pbtHarness) recordSeal(t *rapid.T) {
	number := rapid.SampledFrom([]string{"SEAL-1", "SEAL-2", ""}).Draw(t, "seal")
	h.run(t, "RecordSeal", h.m.state != trailer.Departed && number != "", func() error { return h.tr.RecordSeal(number) }, func(*pbtModel) {
		if h.tr.SealNumber() != number || h.tr.SealState() != trailer.SealIntact {
			t.Fatalf("RecordSeal(%q) left seal %q in state %s", number, h.tr.SealNumber(), h.tr.SealState())
		}
	})
}

// recordSealWith exercises the class rules: an unknown class or one below the site minimum is
// refused and, like every refusal, leaves the trailer exactly as it was.
func (h *pbtHarness) recordSealWith(t *rapid.T) {
	classes := []shared.SealClass{"", shared.SealClassIndicative, shared.SealClassSecurity, shared.SealClassHighSecurity}
	class := rapid.SampledFrom(append(classes, "X")).Draw(t, "class")
	minimum := rapid.SampledFrom(classes).Draw(t, "minimum")
	state := rapid.SampledFrom([]trailer.SealState{"", trailer.SealIntact, trailer.SealApplied, trailer.SealBroken}).Draw(t, "sealState")
	ok := h.m.state != trailer.Departed && (class == "" || class.Valid()) && class.Satisfies(minimum) && state != trailer.SealBroken
	h.run(t, "RecordSealWith", ok, func() error {
		return h.tr.RecordSealWith(trailer.SealRecord{Number: "SEAL-9", Class: class, State: state, Minimum: minimum})
	}, func(*pbtModel) {
		if h.tr.SealNumber() != "SEAL-9" || h.tr.SealClass() != class {
			t.Fatalf("RecordSealWith left seal %q class %q", h.tr.SealNumber(), h.tr.SealClass())
		}
	})
}

func (h *pbtHarness) breakSeal(t *rapid.T) {
	now := h.now()
	sealed := h.tr.SealState() == trailer.SealIntact || h.tr.SealState() == trailer.SealApplied || h.tr.SealState() == trailer.SealVerified || h.tr.SealState() == trailer.SealMismatch
	hadHold := h.m.hold
	h.run(t, "BreakSeal", h.m.state != trailer.Departed && sealed, func() error { return h.tr.BreakSeal(now) }, func(m *pbtModel) {
		if hadHold == "" {
			m.hold = trailer.HoldSealBroken
		}
		if h.tr.SealState() != trailer.SealBroken {
			t.Fatalf("BreakSeal left the seal %s", h.tr.SealState())
		}
	})
}

func (h *pbtHarness) recordLoad(t *rapid.T) {
	load := rapid.SampledFrom([]shared.LoadState{shared.LoadEmpty, shared.LoadPartial, "SLOSHED"}).Draw(t, "load")
	h.run(t, "RecordLoadState", h.m.state != trailer.Departed && load.Valid(), func() error { return h.tr.RecordLoadState(load) }, func(m *pbtModel) { m.load = load })
}

// flagDisplacement is the idempotent command: a second flag at the same place raises nothing.
func (h *pbtHarness) flagDisplacement(t *rapid.T) {
	now := h.now()
	before := h.tr.Snapshot()
	h.tr.PullEvents()
	changed, err := h.tr.FlagDisplacement(trailer.DoorClosed, "closure", now)
	events := h.tr.PullEvents()
	if err != nil {
		t.Fatalf("FlagDisplacement with a valid reason: %v", err)
	}
	atPlace := h.m.state == trailer.Parked || h.m.state == trailer.Docked
	if changed && !atPlace {
		t.Fatalf("FlagDisplacement flagged a %s trailer", h.m.state)
	}
	if !changed && (len(events) != 0 || !reflect.DeepEqual(before, h.tr.Snapshot())) {
		t.Fatalf("an unchanged FlagDisplacement raised %d events or changed the trailer", len(events))
	}
	if again, _ := h.tr.FlagDisplacement(trailer.DoorClosed, "closure", now); again {
		t.Fatal("FlagDisplacement is not idempotent at one place")
	}
	h.tr.PullEvents()
}

// check holds after every step: the aggregate agrees with the model, the shape invariants of the
// state hold, the version never goes down and the persisted form restores to the same trailer.
func (h *pbtHarness) check(t *rapid.T) {
	tr, m := h.tr, h.m
	if tr.State() != m.state || tr.Location() != m.loc || tr.DoorWork() != m.work || tr.Hold() != m.hold ||
		tr.SecuredBy() != m.securedBy || tr.LoadState() != m.load || tr.Origin() != m.origin {
		t.Fatalf("aggregate and model diverged:\naggregate state=%s loc=%v work=%q hold=%q secured=%q load=%s origin=%v\nmodel     %+v",
			tr.State(), tr.Location(), tr.DoorWork(), tr.Hold(), tr.SecuredBy(), tr.LoadState(), tr.Origin(), m)
	}
	pbtCheckShape(t, tr)
	if tr.Version() < h.last {
		t.Fatalf("version went down: %d -> %d", h.last, tr.Version())
	}
	h.last = tr.Version()
	back, err := trailer.Restore(tr.Snapshot())
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a live trailer: %v", err)
	}
	if !reflect.DeepEqual(back.Snapshot(), tr.Snapshot()) {
		t.Fatalf("Snapshot/Restore round trip changed the trailer:\n%+v\n%+v", tr.Snapshot(), back.Snapshot())
	}
	if tr.DwellMinutes(at(h.clock)) < 0 {
		t.Fatal("negative dwell")
	}
}

// pbtCheckShape: where a trailer rests follows from its state.
func pbtCheckShape(t *rapid.T, tr *trailer.Trailer) {
	switch tr.State() {
	case trailer.Parked:
		if tr.Location().Kind != shared.Spot || tr.DoorWork() != "" {
			t.Fatalf("PARKED trailer at %v with door work %q", tr.Location(), tr.DoorWork())
		}
	case trailer.Docked:
		if tr.Location().Kind != shared.Door || tr.DoorWork() == "" {
			t.Fatalf("DOCKED trailer at %v with door work %q", tr.Location(), tr.DoorWork())
		}
	default:
		if !tr.Location().IsZero() || tr.DoorWork() != "" || tr.Secured() {
			t.Fatalf("%s trailer at %v with door work %q secured=%v", tr.State(), tr.Location(), tr.DoorWork(), tr.Secured())
		}
	}
	if tr.Secured() && tr.State() != trailer.Docked {
		t.Fatalf("a %s trailer is secured", tr.State())
	}
}

// TestTrailerLifecycleModelProp: any sequence of commands, in any order, with valid and invalid
// arguments, keeps the aggregate equal to the documented model.
func TestTrailerLifecycleModelProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		h := newPBTHarness(rt)
		rt.Repeat(map[string]func(*rapid.T){
			"arrive": h.arrive, "startMoving": h.startMoving, "returnToOrigin": h.returnToOrigin, "depart": h.depart,
			"secure": h.secure, "releaseSecuring": h.releaseSecuring, "startDoorWork": h.startDoorWork,
			"completeDoorWork": h.completeDoorWork, "placeHold": h.placeHold, "releaseHold": h.releaseHold,
			"recordSeal": h.recordSeal, "recordSealWith": h.recordSealWith, "breakSeal": h.breakSeal, "recordLoad": h.recordLoad,
			"flagDisplacement": h.flagDisplacement, "": h.check,
		})
	})
}

// TestTrailerDepartedIsTerminalProp: once DEPARTED, no movement or door command is accepted.
func TestTrailerDepartedIsTerminalProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		tr := parkedForProp(rt)
		now := at(10)
		if err := tr.Depart("visit-out", now); err != nil {
			rt.Fatalf("Depart a parked trailer: %v", err)
		}
		p := placeAt(rapid.SampledFrom([]shared.Location{spot1, spot2, door1, pbtDoor2}).Draw(rt, "target"))
		for name, err := range map[string]error{
			"StartMoving": tr.StartMoving(now), "ArriveAt": tr.ArriveAt(p, now), "Depart": tr.Depart("again", now),
			"StartDoorWork": tr.StartDoorWork(now), "PlaceHold": tr.PlaceHold(trailer.HoldDamaged, now),
			"RecordSeal": tr.RecordSeal("S-9"), "BreakSeal": tr.BreakSeal(now), "RecordLoadState": tr.RecordLoadState(shared.LoadEmpty),
		} {
			if err == nil {
				rt.Fatalf("%s was accepted on a DEPARTED trailer", name)
			}
		}
		if tr.State() != trailer.Departed {
			rt.Fatalf("state %s after commands on a DEPARTED trailer", tr.State())
		}
	})
}

func parkedForProp(t *rapid.T) *trailer.Trailer {
	tr, err := trailer.RecordArrival(arrival())
	if err != nil {
		t.Fatalf("RecordArrival: %v", err)
	}
	if err := tr.ArriveAt(placeAt(rapid.SampledFrom([]shared.Location{spot1, spot2, pbtSpot3}).Draw(t, "spot")), at(1)); err != nil {
		t.Fatalf("ArriveAt: %v", err)
	}
	return tr
}

// TestTrailerDwellProp: the dwell is the whole minutes since arrival, never negative, and the
// dwell alert is raised at most once and only at or past the threshold.
func TestTrailerDwellProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		tr := parkedForProp(rt)
		tr.PullEvents()
		threshold := rapid.Int64Range(-5, 600).Draw(rt, "threshold")
		raised := 0
		for range rapid.IntRange(1, 6).Draw(rt, "sweeps") {
			now := t0.Add(time.Duration(rapid.IntRange(-30, 1200).Draw(rt, "minutes")) * time.Minute)
			dwell := tr.DwellMinutes(now)
			if want := max(int64(now.Sub(t0)/time.Minute), 0); dwell != want {
				rt.Fatalf("DwellMinutes(%v) = %d, want %d", now, dwell, want)
			}
			if tr.SweepDwell(now, threshold) {
				raised++
				if threshold < 1 || dwell < threshold {
					rt.Fatalf("alert raised at dwell %d for threshold %d", dwell, threshold)
				}
			}
		}
		if raised > 1 {
			rt.Fatalf("dwell alert raised %d times", raised)
		}
	})
}
