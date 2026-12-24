package trailer_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
)

// tmModel is the independent model of one trailer: the documented state machine (where it
// rests, its door work, hold, securing, seal, classification, load, the displacement flag and
// the dwell alert) and the version. It is written from the package comments and ADRs 0012-0015
// and 0022; none of the aggregate's code is reused.
type tmModel struct {
	state       trailer.State
	loc         shared.Location
	work        trailer.DoorWork
	origin      shared.Location
	originWork  trailer.DoorWork
	hold        trailer.HoldReason
	securedBy   trailer.SecuringMethod
	load        shared.LoadState
	hasASN      bool
	outboundRef string
	purpose     shared.Purpose
	seal        trailer.SealState
	sealNumber  string
	sealClass   shared.SealClass
	class       trailer.Classification
	visitID     string
	departed    time.Time
	flagged     bool
	alerted     bool
	version     int64
}

// tmVariant is one way a trailer passes the gate.
type tmVariant struct {
	name string
	in   func() trailer.ArrivalInput
}

var tmVariants = []tmVariant{
	{"inbound", arrival},
	{"outbound", func() trailer.ArrivalInput {
		in := arrival()
		in.Purpose, in.ASNNumbers, in.Load, in.SealNumber, in.SealClass = shared.PurposeLiveLoad, nil, shared.LoadEmpty, "SEAL-0", shared.SealClassSecurity
		return in
	}},
	{"drop", func() trailer.ArrivalInput {
		in := arrival()
		in.Purpose, in.ASNNumbers, in.SealNumber = shared.PurposeDrop, nil, "SEAL-0"
		in.Classification = trailer.Classification{HazmatClass: "3", UNNumber: "UN1203"}
		return in
	}},
	{"outbound-ref", func() trailer.ArrivalInput {
		in := arrival()
		in.Purpose, in.ASNNumbers, in.OutboundRef = shared.PurposeDrop, nil, "OB-1"
		in.Classification = trailer.Classification{RequiresTemperatureControl: true}
		return in
	}},
}

var (
	tmSpot3  = shared.Location{Kind: shared.Spot, Code: "WH1-P3"}
	tmDoor2  = shared.Location{Kind: shared.Door, Code: "WH1-D2"}
	tmPlaces = []shared.Location{spot1, spot2, tmSpot3, door1, tmDoor2}
)

type tmHarness struct {
	cov   *modelCoverage
	tr    *trailer.Trailer
	m     tmModel
	clock time.Time
}

func newTMHarness(t *rapid.T, cov *modelCoverage) *tmHarness {
	v := rapid.SampledFrom(tmVariants).Draw(t, "variant")
	in := v.in()
	tr, err := trailer.RecordArrival(in)
	if err != nil {
		t.Fatalf("RecordArrival %s: %v", v.name, err)
	}
	m := tmModel{
		state: trailer.InMove, load: in.Load, hasASN: len(in.ASNNumbers) > 0, outboundRef: in.OutboundRef, purpose: in.Purpose,
		seal: trailer.SealNone, sealNumber: in.SealNumber, sealClass: in.SealClass, class: in.Classification, visitID: in.VisitID, version: 1,
	}
	if in.SealNumber != "" {
		m.seal = trailer.SealIntact
	}
	if evs := tr.PullEvents(); len(evs) != 0 {
		t.Fatalf("RecordArrival raised %d events, want none (the visit raises VisitCheckedIn)", len(evs))
	}
	return &tmHarness{cov: cov, tr: tr, m: m, clock: t0}
}

func (h *tmHarness) now() time.Time {
	h.clock = h.clock.Add(time.Duration(1+h.m.version%3) * time.Minute)
	return h.clock
}

func (h *tmHarness) state() string {
	s := string(h.m.state)
	if h.m.state == trailer.Docked {
		s += "/" + string(h.m.work)
	}
	return s
}

// direction is the documented door direction (Y-9): inbound when ASNs are on a trailer that is
// not empty, outbound with an outbound reference or a LIVE_LOAD or PICKUP visit, else none.
func (m tmModel) direction() string {
	switch {
	case m.hasASN && m.load != shared.LoadEmpty:
		return "in"
	case m.outboundRef != "" || m.purpose == shared.PurposeLiveLoad || m.purpose == shared.PurposePickup:
		return "out"
	}
	return ""
}

// expect checks err against the predicted refusal (want) and the events against the predicted
// names. A refusal must be the documented error and change nothing; an acceptance applies the
// model update (done by the caller afterwards) and must raise exactly names, each of this
// trailer at the given instant.
func (h *tmHarness) expect(t *rapid.T, what string, err, want error, before trailer.Snapshot, at time.Time, names ...string) []shared.Event {
	evs := h.tr.PullEvents()
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s in %s: %v, the model predicts %v", what, h.state(), err, want)
	case want != nil:
		if len(evs) != 0 || !reflect.DeepEqual(before, h.tr.Snapshot()) {
			t.Fatalf("%s refused (%v) but changed the trailer or raised %d event(s)\nbefore %+v\nafter  %+v", what, err, len(evs), before, h.tr.Snapshot())
		}
		h.cov.hit(what + "-refused")
		return nil
	case err != nil:
		t.Fatalf("%s in %s: %v, the model accepts it", what, h.state(), err)
	}
	h.cov.hit(what + "-ok")
	got := make([]string, 0, len(evs))
	for _, e := range evs {
		got = append(got, e.EventName())
		if e.Entity() != "trailer" || e.AggregateID() != "trl-1" || !e.OccurredAt().Equal(at) {
			t.Fatalf("%s raised %s of %s/%s at %v, want trailer trl-1 at %v", what, e.EventName(), e.Entity(), e.AggregateID(), e.OccurredAt(), at)
		}
	}
	if len(names) == 0 {
		names = []string{}
	}
	if !reflect.DeepEqual(got, names) {
		t.Fatalf("%s raised %v, the model predicts %v", what, got, names)
	}
	return evs
}

// eventVersion reads the version field of a versioned trailer event (-1 for one without).
func eventVersion(e shared.Event) int64 {
	switch x := e.(type) {
	case trailer.TrailerParked:
		return x.Version
	case trailer.TrailerDocked:
		return x.Version
	case trailer.TrailerUndocked:
		return x.Version
	case trailer.DoorWorkStarted:
		return x.Version
	case trailer.DoorWorkCompleted:
		return x.Version
	case trailer.TrailerDeparted:
		return x.Version
	case trailer.TrailerSecured:
		return x.Version
	case trailer.TrailerSecuringReleased:
		return x.Version
	case trailer.TrailerHeld:
		return x.Version
	case trailer.TrailerHoldReleased:
		return x.Version
	case trailer.TrailerDisplacementUnresolved:
		return x.Version
	}
	return -1
}

// bump advances the model version and checks every versioned event carries it.
func (h *tmHarness) bump(t *rapid.T, what string, evs []shared.Event) {
	h.m.version++
	for _, e := range evs {
		if v := eventVersion(e); v != -1 && v != h.m.version {
			t.Fatalf("%s: %s carries version %d, the model is at %d", what, e.EventName(), v, h.m.version)
		}
	}
}

// --- placement ---------------------------------------------------------------------------

type tmPlacement struct {
	p    trailer.Placement
	want error
}

// spotAllows is ADR 0014 written out: a hazmat trailer takes only a HAZMAT spot, or at a site
// without one a spot with no kind when the policy allows it; a trailer needing temperature
// control takes only a REEFER_PLUG spot when the site has them; anything else takes any spot.
func spotAllows(c trailer.Classification, s trailer.SiteSpots, kind shared.SpotKind) bool {
	switch {
	case c.HazmatClass != "" && s.HasHazmat:
		return kind == shared.SpotKindHazmat
	case c.HazmatClass != "" && s.AllowHazmatOnUnclassified:
		return kind == shared.SpotKindUnknown
	case c.HazmatClass != "":
		return false
	case c.RequiresTemperatureControl && s.HasReeferPlug:
		return kind == shared.SpotKindReeferPlug
	}
	return true
}

func flowFits(flow trailer.DockFlow, direction string) bool {
	switch direction {
	case "in":
		return flow != trailer.FlowOutbound
	case "out":
		return flow != trailer.FlowInbound
	}
	return true
}

func (h *tmHarness) drawPlacement(t *rapid.T, clean bool) tmPlacement {
	target := rapid.SampledFrom(tmPlaces).Draw(t, "target")
	p := placeAt(target)
	p.Slot.DockFlow = rapid.SampledFrom([]trailer.DockFlow{trailer.FlowBoth, "", trailer.FlowInbound, trailer.FlowOutbound}).Draw(t, "flow")
	p.Slot.SpotKind = rapid.SampledFrom([]shared.SpotKind{shared.SpotKindUnknown, shared.SpotKindParking, shared.SpotKindHazmat, shared.SpotKindReeferPlug}).Draw(t, "spotKind")
	p.Spots = trailer.SiteSpots{HasHazmat: rapid.Bool().Draw(t, "hasHazmat"), HasReeferPlug: rapid.Bool().Draw(t, "hasPlug"), AllowHazmatOnUnclassified: rapid.Bool().Draw(t, "allow")}
	if !clean {
		switch rapid.IntRange(0, 11).Draw(t, "slotFault") {
		case 0:
			p.Slot.Active = false
		case 1:
			p.Slot.Site = "WH2"
		case 2:
			p.Slot.Location = spot2
			if target == spot2 {
				p.Slot.Location = door1
			}
		}
		p.OccupiedBy = rapid.SampledFrom([]string{"", "", "trl-1", "trl-other"}).Draw(t, "occupiedBy")
		p.Closed = rapid.IntRange(0, 3).Draw(t, "closed") == 0
	}
	return tmPlacement{p: p, want: h.predictPlacement(p)}
}

func (h *tmHarness) predictPlacement(p trailer.Placement) error {
	switch {
	case p.Slot.Location != p.Target || !p.Slot.Active || p.Slot.Site != "WH1":
		return trailer.ErrUnknownLocation
	case p.OccupiedBy != "" && p.OccupiedBy != "trl-1":
		return trailer.ErrLocationOccupied
	case p.Target.Kind == shared.Spot && !spotAllows(h.m.class, p.Spots, p.Slot.SpotKind):
		return trailer.ErrPlacementRuleViolated
	case p.Target.Kind == shared.Spot:
		return nil
	case p.Closed:
		return trailer.ErrDoorClosed
	case !flowFits(p.Slot.DockFlow, h.m.direction()):
		return trailer.ErrDoorFlowMismatch
	case h.m.hold != "":
		return trailer.ErrTrailerOnHold
	}
	return nil
}

// arriveAt is ArriveAt with a drawn placement; clean draws only slot facts that are valid.
func (h *tmHarness) arriveAt(t *rapid.T, clean bool) {
	pl := h.drawPlacement(t, clean)
	if err := h.tr.CanPlaceAt(pl.p); !errors.Is(err, pl.want) || (pl.want == nil && err != nil) {
		t.Fatalf("CanPlaceAt(%+v) = %v, the model predicts %v", pl.p, err, pl.want)
	}
	want := pl.want
	if h.m.state != trailer.InMove {
		want = shared.ErrIllegalTransition
	}
	now, before := h.now(), h.tr.Snapshot()
	err := h.tr.ArriveAt(pl.p, now)
	name := "TrailerParked"
	if pl.p.Target.Kind == shared.Door {
		name = "TrailerDocked"
	}
	evs := h.expect(t, "arrive", err, want, before, now, name)
	if want != nil {
		return
	}
	h.bump(t, "arrive", evs)
	h.place(pl.p.Target, trailer.WorkWaiting)
}

func (h *tmHarness) place(target shared.Location, work trailer.DoorWork) {
	h.m.loc, h.m.origin, h.m.originWork = target, shared.Location{}, ""
	if target.Kind == shared.Door {
		h.m.state, h.m.work = trailer.Docked, work
		return
	}
	h.m.state, h.m.work = trailer.Parked, ""
}

func (h *tmHarness) ArriveAt(t *rapid.T) { h.arriveAt(t, false) }

// StartMoving takes the trailer off its place; a secured trailer stays at its door.
func (h *tmHarness) StartMoving(t *rapid.T) {
	var want error
	switch {
	case h.m.state != trailer.Parked && h.m.state != trailer.Docked:
		want = shared.ErrIllegalTransition
	case h.m.securedBy != "":
		want = trailer.ErrTrailerStillSecured
	}
	names := []string{}
	if h.m.state == trailer.Docked {
		names = append(names, "TrailerUndocked")
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "startMoving", h.tr.StartMoving(now), want, before, now, names...)
	if want != nil {
		return
	}
	h.bump(t, "startMoving", evs)
	h.m.origin, h.m.originWork = h.m.loc, h.m.work
	h.m.state, h.m.loc, h.m.work, h.m.flagged = trailer.InMove, shared.Location{}, "", false
}

// ReturnToOrigin puts the trailer back where StartMoving found it, unless someone took it.
func (h *tmHarness) ReturnToOrigin(t *rapid.T) {
	h.returnToOrigin(t, rapid.SampledFrom([]string{"", "trl-1", "trl-other"}).Draw(t, "occupant"))
}

func (h *tmHarness) returnToOrigin(t *rapid.T, occupant string) {
	var want error
	switch {
	case h.m.state != trailer.InMove || h.m.origin.IsZero():
		want = shared.ErrIllegalTransition
	case occupant == "trl-other":
		want = trailer.ErrLocationOccupied
	}
	name := "TrailerParked"
	if h.m.origin.Kind == shared.Door {
		name = "TrailerDocked"
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "returnToOrigin", h.tr.ReturnToOrigin(occupant, now), want, before, now, name)
	if want != nil {
		return
	}
	h.bump(t, "returnToOrigin", evs)
	work := h.m.originWork
	if work == "" {
		work = trailer.WorkWaiting
	}
	h.place(h.m.origin, work)
}

// Depart takes the trailer off site: from a spot, or from a door once door work is DONE and the
// securing is released.
func (h *tmHarness) Depart(t *rapid.T) {
	visit := rapid.SampledFrom([]string{"visit-out", ""}).Draw(t, "visit")
	var want error
	switch {
	case h.m.state == trailer.Docked && h.m.work != trailer.WorkDone:
		want = trailer.ErrDoorWorkOpen
	case h.m.state != trailer.Parked && h.m.state != trailer.Docked:
		want = shared.ErrIllegalTransition
	case h.m.securedBy != "":
		want = trailer.ErrTrailerStillSecured
	}
	names := []string{"TrailerDeparted"}
	if h.m.state == trailer.Docked {
		names = []string{"TrailerUndocked", "TrailerDeparted"}
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "depart", h.tr.Depart(visit, now), want, before, now, names...)
	if want != nil {
		return
	}
	h.bump(t, "depart", evs)
	if visit != "" {
		h.m.visitID = visit
	}
	d := evs[len(evs)-1].(trailer.TrailerDeparted)
	if d.DwellMinutes != int64(now.Sub(t0)/time.Minute) || d.LoadState != h.m.load || tmDeref(d.VisitID) != h.m.visitID || tmDeref(d.SealNumber) != h.m.sealNumber {
		t.Fatalf("TrailerDeparted %+v, want dwell %d, load %s, visit %s", d, int64(now.Sub(t0)/time.Minute), h.m.load, h.m.visitID)
	}
	h.m.state, h.m.loc, h.m.work, h.m.flagged, h.m.departed = trailer.Departed, shared.Location{}, "", false, now
}

func tmDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Secure engages the restraint or chocks a DOCKED trailer; the same method again is a no-op.
func (h *tmHarness) Secure(t *rapid.T) {
	method := rapid.SampledFrom([]trailer.SecuringMethod{trailer.SecuredByRestraint, trailer.SecuredByWheelChock, "", "MAGNET"}).Draw(t, "method")
	performer := rapid.SampledFrom([]string{"", "op-1", strings.Repeat("o", 64), strings.Repeat("o", 65)}).Draw(t, "performer")
	if h.m.securedBy != "" && rapid.Bool().Draw(t, "sameMethod") { // anchored: the idempotent repeat
		method, performer = h.m.securedBy, "op-2"
	}
	h.secure(t, method, performer)
}

func (h *tmHarness) secure(t *rapid.T, method trailer.SecuringMethod, performer string) {
	var want error
	noop := false
	switch {
	case h.m.state != trailer.Docked:
		want = shared.ErrIllegalTransition
	case method != trailer.SecuredByRestraint && method != trailer.SecuredByWheelChock, len(performer) > 64:
		want = shared.ErrValidation
	case h.m.securedBy == method:
		noop = true
	case h.m.securedBy != "":
		want = shared.ErrIllegalTransition
	}
	now, before := h.now(), h.tr.Snapshot()
	changed, err := h.tr.Secure(trailer.Securing{Method: method, PerformerRef: performer}, now)
	if noop {
		h.cov.hit("secure-again")
		if changed || err != nil || len(h.tr.PullEvents()) != 0 || !reflect.DeepEqual(before, h.tr.Snapshot()) {
			t.Fatalf("Secure with the same method: changed=%v err=%v, want an untouched no-op", changed, err)
		}
		return
	}
	evs := h.expect(t, "secure", err, want, before, now, "TrailerSecured")
	if (want == nil) != changed {
		t.Fatalf("Secure reported changed=%v, the model predicts %v", changed, want == nil)
	}
	if want != nil {
		return
	}
	h.bump(t, "secure", evs)
	h.m.securedBy = method
}

// ReleaseSecuring ends the securing, never while door work is IN_PROGRESS.
func (h *tmHarness) ReleaseSecuring(t *rapid.T) {
	var want error
	switch {
	case h.m.securedBy == "":
		want = trailer.ErrTrailerNotSecured
	case h.m.work == trailer.WorkInProgress:
		want = trailer.ErrDoorWorkOpen
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "releaseSecuring", h.tr.ReleaseSecuring(now), want, before, now, "TrailerSecuringReleased")
	if want != nil {
		return
	}
	h.bump(t, "releaseSecuring", evs)
	h.m.securedBy = ""
}

// StartDoorWork begins work on a WAITING docked trailer, not while held, and with the interlock
// policy only on a secured one.
func (h *tmHarness) StartDoorWork(t *rapid.T) {
	rule := trailer.DoorWorkRule{RequireSecured: rapid.Bool().Draw(t, "requireSecured")}
	var want error
	switch {
	case h.m.state != trailer.Docked || h.m.work != trailer.WorkWaiting:
		want = shared.ErrIllegalTransition
	case h.m.hold != "":
		want = trailer.ErrTrailerOnHold
	case rule.RequireSecured && h.m.securedBy == "":
		want = trailer.ErrTrailerNotSecured
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "startDoorWork", h.tr.StartDoorWorkWith(rule, now), want, before, now, "DoorWorkStarted")
	if want != nil {
		return
	}
	h.bump(t, "startDoorWork", evs)
	h.m.work = trailer.WorkInProgress
}

func (h *tmHarness) completeDoorWork(t *rapid.T, load shared.LoadState) {
	var want error
	switch {
	case h.m.state != trailer.Docked || h.m.work != trailer.WorkInProgress:
		want = shared.ErrIllegalTransition
	case load != shared.LoadEmpty && load != shared.LoadLoaded && load != shared.LoadPartial:
		want = shared.ErrValidation
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "completeDoorWork", h.tr.CompleteDoorWork(load, now), want, before, now, "DoorWorkCompleted")
	if want != nil {
		return
	}
	h.bump(t, "completeDoorWork", evs)
	if c := evs[0].(trailer.DoorWorkCompleted); c.LoadState != load || c.DoorCode != h.m.loc.Code {
		t.Fatalf("DoorWorkCompleted %+v, want load %s at %s", c, load, h.m.loc.Code)
	}
	h.m.work, h.m.load = trailer.WorkDone, load
}

func (h *tmHarness) CompleteDoorWork(t *rapid.T) {
	h.completeDoorWork(t, rapid.SampledFrom([]shared.LoadState{shared.LoadEmpty, shared.LoadLoaded, shared.LoadPartial, "FULL-ISH"}).Draw(t, "load"))
}

// RecordLoadState records the load of a trailer still on site; it raises nothing.
func (h *tmHarness) RecordLoadState(t *rapid.T) {
	load := rapid.SampledFrom([]shared.LoadState{shared.LoadEmpty, shared.LoadPartial, shared.LoadLoaded, "SLOSHED"}).Draw(t, "load")
	var want error
	switch {
	case h.m.state == trailer.Departed:
		want = shared.ErrIllegalTransition
	case load != shared.LoadEmpty && load != shared.LoadLoaded && load != shared.LoadPartial:
		want = shared.ErrValidation
	}
	before := h.tr.Snapshot()
	if h.expect(t, "recordLoad", h.tr.RecordLoadState(load), want, before, h.clock); want != nil {
		return
	}
	h.m.version++
	h.m.load = load
}

func (h *tmHarness) placeHold(t *rapid.T, reason trailer.HoldReason) {
	var want error
	switch {
	case h.m.state == trailer.Departed:
		want = shared.ErrIllegalTransition
	case !tmHoldReasons[reason]:
		want = shared.ErrValidation
	case h.m.hold != "":
		want = trailer.ErrTrailerOnHold
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "placeHold", h.tr.PlaceHold(reason, now), want, before, now, "TrailerHeld")
	if want != nil {
		return
	}
	h.bump(t, "placeHold", evs)
	if e := evs[0].(trailer.TrailerHeld); e.Reason != reason {
		t.Fatalf("TrailerHeld %+v, want reason %s", e, reason)
	}
	h.m.hold = reason
}

var tmHoldReasons = map[trailer.HoldReason]bool{
	trailer.HoldDamaged: true, trailer.HoldSealBroken: true, trailer.HoldNotFound: true, trailer.HoldQuality: true, trailer.HoldSecurity: true,
}

func (h *tmHarness) PlaceHold(t *rapid.T) {
	h.placeHold(t, rapid.SampledFrom([]trailer.HoldReason{trailer.HoldDamaged, trailer.HoldSecurity, trailer.HoldQuality, trailer.HoldNotFound, "", "BORED"}).Draw(t, "reason"))
}

// ReleaseHold removes a hold; there must be one.
func (h *tmHarness) ReleaseHold(t *rapid.T) {
	var want error
	if h.m.hold == "" {
		want = trailer.ErrTrailerNotOnHold
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "releaseHold", h.tr.ReleaseHold(now), want, before, now, "TrailerHoldReleased")
	if want != nil {
		return
	}
	h.bump(t, "releaseHold", evs)
	h.m.hold = ""
}

var tmClassRank = map[shared.SealClass]int{shared.SealClassIndicative: 1, shared.SealClassSecurity: 2, shared.SealClassHighSecurity: 3}

// RecordSealWith records a seal INTACT or APPLIED with an optional class against a site
// minimum (I < S < H; a seal without a class never meets a minimum).
func (h *tmHarness) RecordSealWith(t *rapid.T) {
	number := rapid.SampledFrom([]string{"SEAL-1", "SEAL-2", "", " ", strings.Repeat("s", 64), strings.Repeat("s", 65)}).Draw(t, "seal")
	classes := []shared.SealClass{"", shared.SealClassIndicative, shared.SealClassSecurity, shared.SealClassHighSecurity}
	class := rapid.SampledFrom(append(classes, "X")).Draw(t, "class")
	minimum := rapid.SampledFrom(classes).Draw(t, "minimum")
	state := rapid.SampledFrom([]trailer.SealState{"", trailer.SealIntact, trailer.SealApplied, trailer.SealBroken, trailer.SealVerified}).Draw(t, "sealState")
	var want error
	switch {
	case h.m.state == trailer.Departed:
		want = shared.ErrIllegalTransition
	case strings.TrimSpace(number) == "" || len(number) > 64:
		want = shared.ErrValidation
	case class == "X":
		want = shared.ErrInvalidSealClass
	case state != "" && state != trailer.SealIntact && state != trailer.SealApplied:
		want = shared.ErrValidation
	case minimum != "" && (class == "" || tmClassRank[class] < tmClassRank[minimum]):
		want = shared.ErrSealClassTooLow
	}
	before := h.tr.Snapshot()
	if h.expect(t, "recordSeal", h.tr.RecordSealWith(trailer.SealRecord{Number: number, Class: class, State: state, Minimum: minimum}), want, before, h.clock); want != nil {
		return
	}
	h.m.version++
	h.m.sealNumber, h.m.sealClass, h.m.seal = number, class, trailer.SealIntact
	if state == trailer.SealApplied {
		h.m.seal = trailer.SealApplied
	}
}

// BreakSeal marks a present, unbroken seal BROKEN and holds the trailer unless already held.
func (h *tmHarness) BreakSeal(t *rapid.T) {
	unbroken := h.m.seal == trailer.SealIntact || h.m.seal == trailer.SealApplied || h.m.seal == trailer.SealVerified || h.m.seal == trailer.SealMismatch
	var want error
	if h.m.state == trailer.Departed || !unbroken {
		want = shared.ErrIllegalTransition
	}
	names := []string{}
	if h.m.hold == "" {
		names = append(names, "TrailerHeld")
	}
	now, before := h.now(), h.tr.Snapshot()
	evs := h.expect(t, "breakSeal", h.tr.BreakSeal(now), want, before, now, names...)
	if want != nil {
		return
	}
	h.bump(t, "breakSeal", evs)
	h.m.seal = trailer.SealBroken
	if h.m.hold == "" {
		h.m.hold = trailer.HoldSealBroken
	}
}

// CheckSeal compares an INTACT or APPLIED seal with the expected one: equal is VERIFIED, a
// difference MISMATCH with SealExceptionRaised. It never advances the version.
func (h *tmHarness) CheckSeal(t *rapid.T) {
	expected := rapid.SampledFrom([]string{"", h.m.sealNumber, h.m.sealNumber, "SEAL-OTHER", "SEAL-OTHER"}).Draw(t, "expected")
	now, before := h.now(), h.tr.Snapshot()
	raised := h.tr.CheckSeal(expected, now)
	evs := h.tr.PullEvents()
	checkable := expected != "" && (h.m.seal == trailer.SealIntact || h.m.seal == trailer.SealApplied)
	switch {
	case !checkable:
		h.cov.hit("checkSeal-nothing")
		if raised || len(evs) != 0 || !reflect.DeepEqual(before, h.tr.Snapshot()) {
			t.Fatalf("CheckSeal(%q) with seal %s changed the trailer or raised %d events", expected, h.m.seal, len(evs))
		}
	case expected == h.m.sealNumber:
		h.cov.hit("checkSeal-verified")
		if raised || len(evs) != 0 {
			t.Fatalf("CheckSeal with the recorded seal raised %v %d", raised, len(evs))
		}
		h.m.seal = trailer.SealVerified
	default:
		h.cov.hit("checkSeal-mismatch")
		e, ok := tmOnly[trailer.SealExceptionRaised](evs)
		if !raised || !ok || e.ExpectedSealNumber != expected || e.FoundSealNumber != h.m.sealNumber {
			t.Fatalf("CheckSeal(%q) against %q: raised=%v events %+v, want one SealExceptionRaised", expected, h.m.sealNumber, raised, evs)
		}
		h.m.seal = trailer.SealMismatch
	}
}

func tmOnly[E shared.Event](evs []shared.Event) (E, bool) {
	var zero E
	if len(evs) != 1 {
		return zero, false
	}
	e, ok := evs[0].(E)
	return e, ok
}

// Classify replaces what the trailer carries; the same classification is a no-op.
func (h *tmHarness) Classify(t *rapid.T) {
	c := rapid.SampledFrom([]trailer.Classification{
		{}, {HazmatClass: "3", UNNumber: "UN1203"}, {HazmatClass: "1.4"}, {RequiresTemperatureControl: true},
		{HazmatClass: "2.1", RequiresTemperatureControl: true}, {HazmatClass: "10"}, {UNNumber: "UN1203"}, {HazmatClass: "3", UNNumber: "1203"},
	}).Draw(t, "class")
	if rapid.IntRange(0, 3).Draw(t, "sameClass") == 0 { // anchored: the no-op replacement
		c = h.m.class
	}
	var want error
	switch {
	case h.m.state == trailer.Departed:
		want = shared.ErrIllegalTransition
	case c.HazmatClass == "10":
		want = shared.ErrInvalidHazmatClass
	case c.UNNumber == "1203":
		want = shared.ErrInvalidUNNumber
	case c.UNNumber != "" && c.HazmatClass == "":
		want = shared.ErrValidation
	}
	before := h.tr.Snapshot()
	changed, err := h.tr.Classify(c)
	if want == nil && c == h.m.class {
		h.cov.hit("classify-same")
		if changed || err != nil || !reflect.DeepEqual(before, h.tr.Snapshot()) {
			t.Fatalf("Classify with the same classification: changed=%v err=%v", changed, err)
		}
		return
	}
	h.expect(t, "classify", err, want, before, h.clock)
	if changed != (want == nil) {
		t.Fatalf("Classify changed=%v, the model predicts %v", changed, want == nil)
	}
	if want == nil {
		h.m.version++
		h.m.class = c
	}
}

// SweepDwell raises TrailerDwellExceeded once per trailer once the dwell reaches a positive
// threshold.
func (h *tmHarness) SweepDwell(t *rapid.T) {
	threshold := rapid.SampledFrom([]int64{-1, 0, 1, 5, 30, 100000}).Draw(t, "threshold")
	now, before := h.now(), h.tr.Snapshot()
	dwell := int64(now.Sub(t0) / time.Minute)
	if h.m.state == trailer.Departed {
		dwell = int64(h.m.departed.Sub(t0) / time.Minute)
	}
	if got := h.tr.DwellMinutes(now); got != dwell {
		t.Fatalf("DwellMinutes = %d, the model says %d", got, dwell)
	}
	want := h.m.state != trailer.Departed && threshold >= 1 && !h.m.alerted && dwell >= threshold
	raised := h.tr.SweepDwell(now, threshold)
	evs := h.tr.PullEvents()
	if raised != want {
		t.Fatalf("SweepDwell(threshold %d, dwell %d, alerted %v, %s) = %v, the model predicts %v", threshold, dwell, h.m.alerted, h.m.state, raised, want)
	}
	if !want {
		h.cov.hit("sweepDwell-quiet")
		if len(evs) != 0 || !reflect.DeepEqual(before, h.tr.Snapshot()) {
			t.Fatal("a quiet SweepDwell changed the trailer or raised an event")
		}
		return
	}
	h.cov.hit("sweepDwell-alert")
	e, ok := tmOnly[trailer.TrailerDwellExceeded](evs)
	if !ok || e.DwellMinutes != dwell || e.ThresholdMinutes != threshold || tmDeref(e.LocationCode) != h.m.loc.Code {
		t.Fatalf("SweepDwell events %+v, want one TrailerDwellExceeded dwell %d threshold %d at %q", evs, dwell, threshold, h.m.loc.Code)
	}
	h.m.version++
	h.m.alerted = true
}

// FlagDisplacement raises TrailerDisplacementUnresolved once per stay of a PARKED or DOCKED
// trailer; an unknown reason is refused.
func (h *tmHarness) FlagDisplacement(t *rapid.T) {
	reason := rapid.SampledFrom([]trailer.DisplacementReason{trailer.DoorClosed, trailer.SlotRetired, "BORED"}).Draw(t, "displacement")
	now, before := h.now(), h.tr.Snapshot()
	changed, err := h.tr.FlagDisplacement(reason, "closure", now)
	if reason == "BORED" {
		h.expect(t, "flagDisplacement", err, shared.ErrValidation, before, now)
		return
	}
	atPlace := h.m.state == trailer.Parked || h.m.state == trailer.Docked
	if !atPlace || h.m.flagged {
		h.cov.hit("flagDisplacement-quiet")
		if changed || err != nil || len(h.tr.PullEvents()) != 0 || !reflect.DeepEqual(before, h.tr.Snapshot()) {
			t.Fatalf("FlagDisplacement in %s (flagged %v): changed=%v err=%v, want nothing", h.state(), h.m.flagged, changed, err)
		}
		return
	}
	evs := h.expect(t, "flagDisplacement", err, nil, before, now, "TrailerDisplacementUnresolved")
	if !changed {
		t.Fatal("FlagDisplacement raised the event but reported changed=false")
	}
	h.bump(t, "flagDisplacement", evs)
	if e := evs[0].(trailer.TrailerDisplacementUnresolved); e.Reason != reason || e.LocationCode != h.m.loc.Code || e.LocationKind != h.m.loc.Kind ||
		tmDeref(e.DoorWork) != string(h.m.work) {
		t.Fatalf("TrailerDisplacementUnresolved %+v, want %s at %v work %q", e, reason, h.m.loc, h.m.work)
	}
	h.m.flagged = true
}

// Advance runs the real next happy-path command (with the same postconditions as the drawn
// actions), so the deep states -- docked with work done, departed -- are reached in most runs
// even at rapid's default 100 checks (the coverage test runs inside gremlins without
// -rapid.checks).
func (h *tmHarness) Advance(t *rapid.T) {
	switch {
	case h.m.state == trailer.InMove:
		h.advanceInMove(t)
	case h.m.state == trailer.Departed:
	case h.m.hold != "":
		h.ReleaseHold(t)
	case h.m.state == trailer.Docked && h.m.work != trailer.WorkDone:
		h.advanceDoorWork(t)
	case h.m.securedBy != "":
		h.ReleaseSecuring(t)
	case rapid.IntRange(0, 3).Draw(t, "leave") == 0:
		h.Depart(t)
	default:
		h.StartMoving(t)
	}
}

// advanceInMove goes back to the origin now and then (the move was cancelled or its lease
// expired), else arrives at a clean placement.
func (h *tmHarness) advanceInMove(t *rapid.T) {
	if !h.m.origin.IsZero() && rapid.IntRange(0, 3).Draw(t, "goBack") == 0 {
		h.returnToOrigin(t, "")
		return
	}
	h.arriveAt(t, true)
}

// advanceDoorWork secures (the second time it is the idempotent no-op), starts or completes
// the door work of a DOCKED trailer.
func (h *tmHarness) advanceDoorWork(t *rapid.T) {
	switch {
	case h.m.work == trailer.WorkWaiting && rapid.Bool().Draw(t, "secureFirst"):
		h.secure(t, trailer.SecuredByRestraint, "op-1")
	case h.m.work == trailer.WorkWaiting:
		h.StartDoorWork(t)
	default:
		h.completeDoorWork(t, shared.LoadEmpty)
	}
}

// check: the aggregate reads as the model, where it rests follows from its state, and the
// persisted form restores to the same trailer.
func (h *tmHarness) check(t *rapid.T) {
	tr, m := h.tr, h.m
	got := tmView{
		state: tr.State(), loc: tr.Location(), work: tr.DoorWork(), origin: tr.Origin(), hold: tr.Hold(), securedBy: tr.SecuredBy(), load: tr.LoadState(),
		seal: tr.SealState(), sealNumber: tr.SealNumber(), sealClass: tr.SealClass(), class: tr.Classification(), version: tr.Version(), secured: tr.Secured(),
	}
	want := tmView{
		state: m.state, loc: m.loc, work: m.work, origin: m.origin, hold: m.hold, securedBy: m.securedBy, load: m.load,
		seal: m.seal, sealNumber: m.sealNumber, sealClass: m.sealClass, class: m.class, version: m.version, secured: m.securedBy != "",
	}
	if got != want {
		t.Fatalf("aggregate and model diverged:\naggregate %+v\nmodel     %+v", got, want)
	}
	h.checkDerived(t)
	pbtCheckShape(t, tr)
	back, err := trailer.Restore(tr.Snapshot())
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a trailer the commands produced: %v\n%+v", err, tr.Snapshot())
	}
	if !reflect.DeepEqual(back.Snapshot(), tr.Snapshot()) {
		t.Fatalf("Snapshot/Restore round trip changed the trailer:\n%+v\n%+v", tr.Snapshot(), back.Snapshot())
	}
}

// tmView is what the getters say about the trailer, compared as a whole with the model.
type tmView struct {
	state      trailer.State
	loc        shared.Location
	work       trailer.DoorWork
	origin     shared.Location
	hold       trailer.HoldReason
	securedBy  trailer.SecuringMethod
	load       shared.LoadState
	seal       trailer.SealState
	sealNumber string
	sealClass  shared.SealClass
	class      trailer.Classification
	version    int64
	secured    bool
}

// tmDerived is what the trailer derives from its state, compared as a whole with the model.
type tmDerived struct {
	released, releasedWithMove, workInProgress, mustStay, loading, flagged bool
	flaggedAt                                                              string
}

func (h *tmHarness) checkDerived(t *rapid.T) {
	tr, m := h.tr, h.m
	at, from := tr.DisplacementFlaggedAt()
	leave := tr.CanLeaveDoor()
	if leave != nil && !errors.Is(leave, trailer.ErrTrailerStillSecured) {
		t.Fatalf("CanLeaveDoor = %v, want ErrTrailerStillSecured or nil", leave)
	}
	got := tmDerived{
		released: tr.ReleasedForDeparture(false), releasedWithMove: tr.ReleasedForDeparture(true), workInProgress: tr.WorkInProgress(),
		mustStay: leave != nil, loading: tr.Loading(), flagged: !at.IsZero(), flaggedAt: from,
	}
	docked := m.state == trailer.Docked
	want := tmDerived{
		released: m.state == trailer.Parked || (docked && m.work == trailer.WorkDone), workInProgress: docked && m.work == trailer.WorkInProgress,
		mustStay: docked && m.securedBy != "", loading: m.direction() == "out" || m.load == shared.LoadEmpty, flagged: m.flagged,
	}
	if m.flagged {
		want.flaggedAt = m.loc.Code
	}
	if got != want {
		t.Fatalf("derived facts %+v, the model says %+v (state %s)", got, want, h.state())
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
}

// tmWeights is the action menu of the explicit step loop; advance is weighted so that a run
// reaches the end of the lifecycle, the other actions keep firing illegal commands at every
// state on the way.
var tmWeights = []struct {
	name   string
	weight int
}{
	{"advance", 6}, {"arrive", 2}, {"startMoving", 2}, {"returnToOrigin", 2}, {"depart", 2}, {"secure", 3}, {"releaseSecuring", 2},
	{"startDoorWork", 2}, {"completeDoorWork", 2}, {"recordLoad", 1}, {"placeHold", 2}, {"releaseHold", 1}, {"recordSeal", 2},
	{"breakSeal", 1}, {"checkSeal", 3}, {"classify", 2}, {"sweepDwell", 2}, {"flagDisplacement", 2},
}

func (h *tmHarness) actions() map[string]func(*rapid.T) {
	return map[string]func(*rapid.T){
		"advance": h.Advance, "arrive": h.ArriveAt, "startMoving": h.StartMoving, "returnToOrigin": h.ReturnToOrigin, "depart": h.Depart,
		"secure": h.Secure, "releaseSecuring": h.ReleaseSecuring, "startDoorWork": h.StartDoorWork, "completeDoorWork": h.CompleteDoorWork,
		"recordLoad": h.RecordLoadState, "placeHold": h.PlaceHold, "releaseHold": h.ReleaseHold, "recordSeal": h.RecordSealWith,
		"breakSeal": h.BreakSeal, "checkSeal": h.CheckSeal, "classify": h.Classify, "sweepDwell": h.SweepDwell, "flagDisplacement": h.FlagDisplacement,
	}
}

// runTrailerModel uses an explicit 5-80 step loop with a weighted menu rather than t.Repeat:
// with eighteen uniform actions t.Repeat reaches DONE door work and DEPARTED in only part of
// the runs (PBT.md, "Model-based coverage").
func runTrailerModel(t *testing.T, cov *modelCoverage) {
	var menu []string
	for _, w := range tmWeights {
		for range w.weight {
			menu = append(menu, w.name)
		}
	}
	rapid.Check(t, func(rt *rapid.T) {
		h := newTMHarness(rt, cov)
		acts := h.actions()
		if cov != nil {
			for name := range acts {
				cov.declared[name] = true
			}
		}
		h.check(rt)
		for range rapid.IntRange(5, 80).Draw(rt, "steps") {
			name := rapid.SampledFrom(menu).Draw(rt, "action")
			acts[name](rt)
			cov.hit(name)
			h.check(rt)
			if cov != nil {
				cov.states[h.state()]++
			}
		}
	})
}

// TestTrailerLifecycleModelProp: any sequence of the trailer's commands, in any order, legal and
// illegal for the current state, with valid and invalid arguments, agrees with the documented
// model: each refusal is the documented error and changes nothing, each acceptance raises
// exactly the predicted events at the predicted version, and every reachable trailer survives
// Snapshot/Restore.
func TestTrailerLifecycleModelProp(t *testing.T) { runTrailerModel(t, nil) }

// TestTrailerLifecycleModelPropCoverage: the generators reach every command outcome and every
// state, including door work DONE and DEPARTED.
func TestTrailerLifecycleModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runTrailerModel(t, cov)
	var outcomes []string
	for _, w := range tmWeights {
		if w.name != "advance" && w.name != "checkSeal" && w.name != "sweepDwell" {
			outcomes = append(outcomes, w.name+"-refused")
		}
	}
	for _, ok := range []string{"arrive", "startMoving", "returnToOrigin", "depart", "secure", "releaseSecuring", "startDoorWork",
		"completeDoorWork", "recordLoad", "placeHold", "releaseHold", "recordSeal", "breakSeal", "classify", "flagDisplacement"} {
		outcomes = append(outcomes, ok+"-ok")
	}
	outcomes = append(outcomes, "secure-again", "classify-same", "checkSeal-nothing", "checkSeal-verified", "checkSeal-mismatch",
		"sweepDwell-quiet", "sweepDwell-alert", "flagDisplacement-quiet")
	cov.require(t, outcomes, string(trailer.InMove), string(trailer.Parked), "DOCKED/WAITING", "DOCKED/IN_PROGRESS", "DOCKED/DONE", string(trailer.Departed))
}
