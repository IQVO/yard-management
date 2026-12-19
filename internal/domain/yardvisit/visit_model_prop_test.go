package yardvisit_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardvisit"
)

// The model's own tables of gate input -> documented outcome. They are written out by hand
// from the rules in the package comment and CLAUDE.md, so the model never calls the
// aggregate's validators.

// mvParty is the who-and-when of a visit with the refusal the rules predict for it.
type mvParty struct {
	id, site, carrier, scac, plate, driver string
	noTime                                 bool
	err                                    error
}

var mvParties = []mvParty{
	{id: "v", site: "WH1", carrier: "Acme Freight", scac: "ACME", plate: "ABC1D23", driver: "drv-7"},
	{id: "v", site: "WH1", carrier: "Acme Freight", scac: "", plate: "P", driver: ""},
	{id: "v", site: "WH1", carrier: strings.Repeat("c", 100), scac: "AB", plate: strings.Repeat("p", 32), driver: strings.Repeat("d", 64)},
	{id: "", site: "WH1", carrier: "Acme", plate: "P", err: shared.ErrValidation},
	{id: "v", site: "  ", carrier: "Acme", plate: "P", err: shared.ErrValidation},
	{id: "v", site: "WH1", carrier: "Acme", plate: strings.Repeat("p", 33), err: shared.ErrValidation},
	{id: "v", site: "WH1", carrier: "Acme", plate: "P", driver: "d\x00", err: shared.ErrValidation},
	{id: "v", site: "WH1", carrier: " ", plate: "P", err: shared.ErrInvalidCarrier},
	{id: "v", site: "WH1", carrier: strings.Repeat("c", 101), plate: "P", err: shared.ErrInvalidCarrier},
	{id: "v", site: "WH1", carrier: "Acme", scac: "acme", plate: "P", err: shared.ErrInvalidCarrier},
	{id: "v", site: "WH1", carrier: "Acme", scac: "A", plate: "P", err: shared.ErrInvalidCarrier},
	{id: "v", site: "WH1", carrier: "Acme", plate: "P", noTime: true, err: shared.ErrValidation},
}

// mvTrailer is one trailer at the gate and whether the rules accept it.
type mvTrailer struct {
	ref yardvisit.TrailerRef
	bad bool
}

var mvTrailers = []mvTrailer{
	{ref: yardvisit.TrailerRef{ID: "trl-1", UnitNumber: "TR-1", SCAC: "ACME", Kind: shared.KindDryVan, Load: shared.LoadLoaded}},
	{ref: yardvisit.TrailerRef{ID: "trl-2", UnitNumber: "TR-2", Kind: shared.KindReefer, Load: shared.LoadEmpty, SealClass: shared.SealClassHighSecurity}},
	{ref: yardvisit.TrailerRef{ID: "trl-3", UnitNumber: "TR-3", Kind: shared.KindFlatbed, Load: shared.LoadPartial, HazmatClass: "3", UNNumber: "UN1203"}},
	{ref: yardvisit.TrailerRef{ID: "trl-4", UnitNumber: "TR-4", Kind: "BOAT", Load: shared.LoadLoaded}, bad: true},
	{ref: yardvisit.TrailerRef{ID: "trl-5", UnitNumber: "TR-5", Kind: shared.KindDryVan, Load: "SOGGY"}, bad: true},
	{ref: yardvisit.TrailerRef{ID: "trl-6", UnitNumber: "TR-6", Kind: shared.KindDryVan, Load: shared.LoadEmpty, UNNumber: "UN1203"}, bad: true},
	{ref: yardvisit.TrailerRef{ID: "trl-7", UnitNumber: " ", Kind: shared.KindDryVan, Load: shared.LoadEmpty}, bad: true},
}

// mvVisit is the independent model of the one visit under test.
type mvVisit struct {
	state       yardvisit.State
	purpose     shared.Purpose
	appointment string
	flag        yardvisit.CarrierFlag
	reason      yardvisit.RejectionReason
	trailersIn  []string
	trailersOut []string
	arrived     time.Time
	departed    time.Time
	version     int64
}

type visitHarness struct {
	cov   *modelCoverage
	v     *yardvisit.Visit
	m     mvVisit
	clock time.Time
	seq   int
}

func (h *visitHarness) tick() time.Time {
	h.clock = h.clock.Add(7 * time.Minute)
	return h.clock
}

func (h *visitHarness) state() string {
	if h.v == nil {
		return "NONE"
	}
	return string(h.m.state)
}

// expectRefused asserts err is the predicted refusal and that the current visit (if any)
// did not change and raised nothing.
func (h *visitHarness) expectRefused(t *rapid.T, what string, err, want error, got *yardvisit.Visit, before *yardvisit.Snapshot) {
	if !errors.Is(err, want) || got != nil {
		t.Fatalf("%s: got (%v, %v), the model predicts the refusal %v", what, got, err, want)
	}
	if h.v != nil && before != nil {
		if evs := h.v.PullEvents(); len(evs) != 0 {
			t.Fatalf("%s: a refusal raised %d events", what, len(evs))
		}
		if after := h.v.Snapshot(); !reflect.DeepEqual(*before, after) {
			t.Fatalf("%s: a refusal changed the visit\nbefore %+v\nafter  %+v", what, *before, after)
		}
	}
}

func (h *visitHarness) drawParty(t *rapid.T) (mvParty, time.Time) {
	p := rapid.SampledFrom(mvParties[:3]).Draw(t, "party")
	if rapid.IntRange(0, 3).Draw(t, "badParty") == 0 {
		p = rapid.SampledFrom(mvParties[3:]).Draw(t, "party")
	}
	h.seq++
	if p.id != "" {
		p.id = p.id + "-" + string(rune('a'+h.seq%26))
	}
	at := h.tick()
	if p.noTime {
		at = time.Time{}
	}
	return p, at
}

// drawTrailers draws 0..3 trailers (sometimes a repeat) and the refusal they imply for the
// purpose: an unknown purpose, a BOBTAIL that brings one, a visit other than BOBTAIL or
// PICKUP that brings none, a bad trailer or a trailer listed twice.
func drawTrailers(t *rapid.T, purpose shared.Purpose) ([]yardvisit.TrailerRef, error) {
	n := rapid.IntRange(0, 3).Draw(t, "trailers")
	var refs []yardvisit.TrailerRef
	bad := false
	seen := map[string]bool{}
	dup := false
	for i := range n {
		tr := rapid.SampledFrom(mvTrailers[:3]).Draw(t, "trailer")
		if rapid.IntRange(0, 5).Draw(t, "badTrailer") == 0 {
			tr = rapid.SampledFrom(mvTrailers[3:]).Draw(t, "bad")
		}
		if i > 0 && rapid.IntRange(0, 4).Draw(t, "repeat") == 0 {
			tr = mvTrailer{ref: refs[0]}
		}
		bad = bad || tr.bad
		dup = dup || seen[tr.ref.ID]
		seen[tr.ref.ID] = true
		refs = append(refs, tr.ref)
	}
	if bad || dup {
		return refs, shared.ErrValidation
	}
	return refs, purposeRefusal(purpose, n)
}

// purposeRefusal: an unknown purpose, a BOBTAIL that brings a trailer, or a visit other than
// BOBTAIL or PICKUP that brings none is a validation error.
func purposeRefusal(purpose shared.Purpose, n int) error {
	switch purpose {
	case shared.PurposeBobtail:
		if n > 0 {
			return shared.ErrValidation
		}
	case shared.PurposePickup:
	case shared.PurposeDrop, shared.PurposeLiveUnload, shared.PurposeLiveLoad:
		if n == 0 {
			return shared.ErrValidation
		}
	default:
		return shared.ErrValidation
	}
	return nil
}

// CheckIn creates a new visit (the harness then follows it). The model predicts the first
// refusal in the documented order: the party, the trailers, the carrier flag, then the
// appointment rules.
func (h *visitHarness) CheckIn(t *rapid.T) {
	p, at := h.drawParty(t)
	purpose := rapid.SampledFrom([]shared.Purpose{shared.PurposeDrop, shared.PurposeLiveUnload, shared.PurposeLiveLoad, shared.PurposePickup, shared.PurposeBobtail, "TOUR"}).Draw(t, "purpose")
	refs, want := drawTrailers(t, purpose)
	if p.err != nil {
		want = p.err
	}
	flag := rapid.SampledFrom([]yardvisit.CarrierFlag{"", "", "", yardvisit.FlagCarrierSuspended, yardvisit.FlagCarrierSuspended, "MAYBE"}).Draw(t, "flag")
	appt := rapid.SampledFrom([]string{"", "appt-1"}).Draw(t, "appointment")
	gate := yardvisit.Gate{
		RequireAppointment: rapid.IntRange(0, 2).Draw(t, "require") == 0, AppointmentKnown: rapid.Bool().Draw(t, "known"), AppointmentBooked: rapid.Bool().Draw(t, "booked"),
	}
	h.checkIn(t, p, at, purpose, refs, want, flag, appt, gate)
}

// Advance is the happy path the uniform draws rarely take: a well-formed outbound or inbound
// check-in of one valid trailer, booked or walk-in. It runs the same command with the same
// postconditions as CheckIn, so the deep states (CHECKED_OUT, a refused seal) are reached.
func (h *visitHarness) Advance(t *rapid.T) {
	p, at := h.drawParty(t)
	if p.err != nil {
		p, at = mvParties[0], h.tick()
		p.id = "v-adv"
	}
	purpose := rapid.SampledFrom([]shared.Purpose{shared.PurposeLiveLoad, shared.PurposePickup, shared.PurposeDrop, shared.PurposeLiveUnload}).Draw(t, "purpose")
	refs := []yardvisit.TrailerRef{rapid.SampledFrom(mvTrailers[:3]).Draw(t, "trailer").ref}
	booked := rapid.Bool().Draw(t, "booked")
	h.checkIn(t, p, at, purpose, refs, nil, "", "appt-1", yardvisit.Gate{AppointmentKnown: true, AppointmentBooked: booked})
}

// gateRefusal adds the refusals that come after the party and the trailers: an unknown carrier
// flag, a named appointment the copy does not know or that does not cover exactly one trailer,
// and a site that requires a BOOKED appointment.
func gateRefusal(want error, flag yardvisit.CarrierFlag, appt string, gate yardvisit.Gate, trailers int) error {
	named := appt != ""
	switch {
	case want != nil:
		return want
	case flag != "" && flag != yardvisit.FlagCarrierSuspended:
		return shared.ErrValidation
	case named && (!gate.AppointmentKnown || trailers != 1):
		return yardvisit.ErrUnknownAppointment
	case gate.RequireAppointment && (!named || !gate.AppointmentBooked):
		return yardvisit.ErrAppointmentRequired
	}
	return nil
}

func (h *visitHarness) checkIn(t *rapid.T, p mvParty, at time.Time, purpose shared.Purpose, refs []yardvisit.TrailerRef, want error,
	flag yardvisit.CarrierFlag, appt string, gate yardvisit.Gate,
) {
	want = gateRefusal(want, flag, appt, gate, len(refs))
	named := appt != ""
	before := h.before()
	v, err := yardvisit.CheckIn(yardvisit.CheckInInput{
		ID: p.id, SiteID: p.site, Carrier: p.carrier, SCAC: p.scac, TractorPlate: p.plate, DriverRef: p.driver, Purpose: purpose,
		AppointmentID: appt, Trailers: refs, Gate: gate, CarrierFlag: flag, At: at,
	})
	if want != nil {
		h.cov.hit("checkin-refused")
		h.expectRefused(t, "CheckIn", err, want, v, before)
		return
	}
	if err != nil {
		t.Fatalf("CheckIn: %v, the model accepts it", err)
	}
	kept := ""
	if named && gate.AppointmentBooked {
		kept = appt
		h.cov.hit("checkin-appointment")
	} else {
		h.cov.hit("checkin-walkin")
	}
	ids := []string{}
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	h.v, h.m = v, mvVisit{state: yardvisit.CheckedIn, purpose: purpose, appointment: kept, flag: flag, trailersIn: ids, trailersOut: []string{}, arrived: at, version: 1}
	h.checkCheckedIn(t, p, refs)
}

func (h *visitHarness) before() *yardvisit.Snapshot {
	if h.v == nil {
		return nil
	}
	s := h.v.Snapshot()
	return &s
}

func (h *visitHarness) checkCheckedIn(t *rapid.T, p mvParty, refs []yardvisit.TrailerRef) {
	trailers := make([]yardvisit.VisitTrailer, 0, len(refs))
	for _, r := range refs {
		trailers = append(trailers, yardvisit.VisitTrailer{
			TrailerID: r.ID, UnitNumber: r.UnitNumber, CarrierSCAC: optStr(r.SCAC), Kind: r.Kind, LoadState: r.Load,
			SealClass: optStr(string(r.SealClass)), HazmatClass: optStr(string(r.HazmatClass)), UNNumber: optStr(string(r.UNNumber)),
			RequiresTemperatureControl: r.RequiresTemperatureControl,
		})
	}
	want := yardvisit.VisitCheckedIn{
		Header: shared.NewHeader("yardvisit", "VisitCheckedIn", p.id, h.m.arrived), VisitID: p.id, SiteID: p.site, Carrier: p.carrier,
		CarrierSCAC: optStr(p.scac), Purpose: h.m.purpose, AppointmentID: optStr(h.m.appointment), Trailers: trailers,
		ArrivedAt: h.m.arrived.UTC().Format(time.RFC3339), Version: 1, CarrierFlag: optStr(string(h.m.flag)),
	}
	if evs := h.v.PullEvents(); !reflect.DeepEqual(evs, []shared.Event{want}) {
		t.Fatalf("CheckIn raised %+v, the model predicts %+v", evs, want)
	}
}

// optStr is a nullable event field: nil for "".
func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// RejectAtGate records a turned-away visit (the harness then follows it).
func (h *visitHarness) RejectAtGate(t *rapid.T) {
	p, at := h.drawParty(t)
	appt := rapid.SampledFrom([]string{"", "appt-9", strings.Repeat("a", 65)}).Draw(t, "appointment")
	reason := rapid.SampledFrom([]yardvisit.RejectionReason{
		yardvisit.ReasonAppointmentRequired, yardvisit.ReasonUnknownAppointment, yardvisit.ReasonSealMismatch,
		yardvisit.ReasonTrailerAlreadyOnSite, yardvisit.ReasonSiteRequest, yardvisit.ReasonCarrierSuspended, "", "BAD_VIBES",
	}).Draw(t, "reason")
	want := p.err
	if want == nil && (len(appt) > 64 || reason == "" || reason == "BAD_VIBES") {
		want = shared.ErrValidation
	}
	before := h.before()
	v, err := yardvisit.RejectAtGate(yardvisit.RejectInput{
		ID: p.id, SiteID: p.site, Carrier: p.carrier, SCAC: p.scac, TractorPlate: p.plate, DriverRef: p.driver, AppointmentID: appt, Reason: reason, At: at,
	})
	if want != nil {
		h.cov.hit("reject-refused")
		h.expectRefused(t, "RejectAtGate", err, want, v, before)
		return
	}
	if err != nil {
		t.Fatalf("RejectAtGate: %v, the model accepts it", err)
	}
	h.cov.hit("reject")
	h.v, h.m = v, mvVisit{state: yardvisit.Rejected, appointment: appt, reason: reason, trailersIn: []string{}, trailersOut: []string{}, arrived: at, version: 1}
	wantEv := yardvisit.VisitRejected{
		Header: shared.NewHeader("yardvisit", "VisitRejected", p.id, at), VisitID: p.id, SiteID: p.site, CarrierSCAC: optStr(p.scac),
		AppointmentID: optStr(appt), Reason: reason, RejectedAt: at.UTC().Format(time.RFC3339),
	}
	if evs := v.PullEvents(); !reflect.DeepEqual(evs, []shared.Event{wantEv}) {
		t.Fatalf("RejectAtGate raised %+v, the model predicts %+v", evs, wantEv)
	}
}

// mvDeparture is a trailer taken out, drawn from the visit's own trailers and strangers.
func (h *visitHarness) drawDepartures(t *rapid.T) []yardvisit.Departure {
	pool := append(append([]string{}, h.m.trailersIn...), "trl-elsewhere", "trl-9")
	n := rapid.IntRange(0, 3).Draw(t, "out")
	out := make([]yardvisit.Departure, 0, n)
	for range n {
		id := rapid.SampledFrom(pool).Draw(t, "outTrailer")
		if rapid.IntRange(0, 9).Draw(t, "blankOut") == 0 {
			id = " "
		}
		d := yardvisit.Departure{TrailerID: id, OnSite: rapid.IntRange(0, 5).Draw(t, "onSite") > 0, Released: rapid.IntRange(0, 5).Draw(t, "released") > 0, Loaded: rapid.Bool().Draw(t, "loaded")}
		if rapid.Bool().Draw(t, "sealed") {
			d.SealNumber = "SEAL-1"
		}
		out = append(out, d)
	}
	return out
}

// predictCheckOut walks the departures in order, as the gate clerk lists them: a blank or
// repeated trailer is a validation error, one not on site or not released is
// ErrTrailerNotReleased, a loaded one without a seal on an outbound visit ErrSealRequired.
func (h *visitHarness) predictCheckOut(out []yardvisit.Departure) (string, error) {
	if h.m.state != yardvisit.CheckedIn {
		return "checkout-illegal", shared.ErrIllegalTransition
	}
	outbound := h.m.purpose == shared.PurposeLiveLoad || h.m.purpose == shared.PurposePickup
	seen := map[string]bool{}
	for _, d := range out {
		switch {
		case strings.TrimSpace(d.TrailerID) == "" || seen[d.TrailerID]:
			return "checkout-invalid", shared.ErrValidation
		case !d.OnSite || !d.Released:
			return "checkout-not-released", yardvisit.ErrTrailerNotReleased
		case outbound && d.Loaded && d.SealNumber == "":
			return "checkout-seal-required", yardvisit.ErrSealRequired
		}
		seen[d.TrailerID] = true
	}
	return "checkout", nil
}

// CheckOut lets the visit leave with the drawn trailers.
func (h *visitHarness) CheckOut(t *rapid.T) {
	if h.v == nil {
		t.Skip("no visit yet")
	}
	out := h.drawDepartures(t)
	minutes := rapid.SampledFrom([]int{-5, 0, 1, 59, 60, 61, 600}).Draw(t, "onSiteMinutes")
	seconds := rapid.SampledFrom([]int{0, 1, 59}).Draw(t, "seconds")
	at := h.m.arrived.Add(time.Duration(minutes)*time.Minute + time.Duration(seconds)*time.Second)
	label, want := h.predictCheckOut(out)
	before := h.v.Snapshot()
	err := h.v.CheckOut(out, at)
	h.cov.hit(label)
	if want != nil {
		h.expectRefused(t, "CheckOut", err, want, nil, &before)
		return
	}
	if err != nil {
		t.Fatalf("CheckOut %+v: %v, the model accepts it", out, err)
	}
	ids := []string{}
	for _, d := range out {
		ids = append(ids, d.TrailerID)
	}
	h.m.state, h.m.trailersOut, h.m.departed, h.m.version = yardvisit.CheckedOut, ids, at, h.m.version+1
	wantMinutes := int64(0)
	if minutes > 0 {
		wantMinutes = int64(minutes)
	}
	wantEv := yardvisit.VisitCheckedOut{
		Header: shared.NewHeader("yardvisit", "VisitCheckedOut", h.v.ID(), at), VisitID: h.v.ID(), SiteID: h.v.SiteID(), TrailersOut: ids,
		DepartedAt: at.UTC().Format(time.RFC3339), OnSiteMinutes: wantMinutes, Version: h.m.version,
	}
	if evs := h.v.PullEvents(); !reflect.DeepEqual(evs, []shared.Event{wantEv}) {
		t.Fatalf("CheckOut raised %+v, the model predicts %+v", evs, wantEv)
	}
}

// check: the aggregate reads as the model, its pending events are empty after every
// command, and the persisted form restores to the same visit.
func (h *visitHarness) check(t *rapid.T) {
	if h.v == nil {
		return
	}
	v, m := h.v, h.m
	if v.State() != m.state || v.Purpose() != m.purpose || v.AppointmentID() != m.appointment || v.CarrierFlag() != m.flag || v.Version() != m.version {
		t.Fatalf("visit %s/%s/%q/%q v%d, model %+v", v.State(), v.Purpose(), v.AppointmentID(), v.CarrierFlag(), v.Version(), m)
	}
	s := v.Snapshot()
	if !reflect.DeepEqual(s.TrailersIn, m.trailersIn) || !reflect.DeepEqual(s.TrailersOut, m.trailersOut) || s.Reason != m.reason ||
		!s.ArrivedAt.Equal(m.arrived) || !s.DepartedAt.Equal(m.departed) {
		t.Fatalf("snapshot %+v, model %+v", s, m)
	}
	if len(v.PullEvents()) != 0 {
		t.Fatal("events left pending after a command")
	}
	back, err := yardvisit.Restore(s)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a visit the commands produced: %v\n%+v", err, s)
	}
	if !reflect.DeepEqual(back.Snapshot(), s) {
		t.Fatalf("Snapshot/Restore round trip changed the visit:\n%+v\n%+v", s, back.Snapshot())
	}
}

func runVisitModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		h := &visitHarness{cov: cov, clock: t0}
		cov.repeat(rt, map[string]func(*rapid.T){
			"checkIn": h.CheckIn, "advance": h.Advance, "rejectAtGate": h.RejectAtGate, "checkOut": h.CheckOut,
		}, h.check, h.state)
	})
}

// TestVisitModelProp: any sequence of check-ins, rejections and check-outs, with valid and
// invalid arguments, agrees with the documented gate rules: every refusal is the documented
// error and changes nothing, every acceptance raises exactly the predicted event, and every
// reachable visit survives Snapshot/Restore.
func TestVisitModelProp(t *testing.T) { runVisitModel(t, nil) }

// TestVisitModelPropCoverage: the generators reach every outcome and every state.
func TestVisitModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runVisitModel(t, cov)
	cov.require(t, []string{
		"checkin-refused", "checkin-appointment", "checkin-walkin", "reject", "reject-refused",
		"checkout", "checkout-illegal", "checkout-invalid", "checkout-not-released", "checkout-seal-required",
	}, string(yardvisit.CheckedIn), string(yardvisit.CheckedOut), string(yardvisit.Rejected))
}
