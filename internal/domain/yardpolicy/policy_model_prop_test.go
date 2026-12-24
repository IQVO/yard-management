package yardpolicy_test

import (
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardpolicy"
)

// ypModel is the independent model of one site's policy: the last accepted declaration (the
// documented defaults before any), whether one was ever made, and the version.
type ypModel struct {
	in       yardpolicy.DeclareInput
	declared bool
	version  int64
}

// ypDefault is the documented default policy (D8): appointments not required, seal mismatch
// FLAG, a 300 s lease, nothing else, suspended carriers not consulted.
func ypDefault() yardpolicy.DeclareInput {
	return yardpolicy.DeclareInput{
		HoldingSpotCodes: []string{}, ParkingZoneIDs: []string{}, DwellThresholdMinutes: map[shared.TrailerKind]int64{},
		LeaseSeconds: 300, SealMismatchAction: yardpolicy.Flag, RequiredInspections: []yardpolicy.InspectionRule{},
		SuspendedCarrierAction: yardpolicy.CarrierNone,
	}
}

type ypHarness struct {
	cov *modelCoverage
	p   *yardpolicy.Policy
	m   ypModel
}

// ypKnownSpots are the Yard slots of the site the declaration may name as holding spots.
var ypKnownSpots = map[string]bool{"H1": true, "H2": true, "H3": true}

func (h *ypHarness) state() string {
	if h.m.declared {
		return "DECLARED"
	}
	return "DEFAULT"
}

// ypRules are inspection rules with whether the documented rules accept them.
var ypRules = []struct {
	r  yardpolicy.InspectionRule
	ok bool
}{
	{yardpolicy.InspectionRule{Gate: shared.GatePreDock, TemplateID: "tractor-trailer-17-point"}, true},
	{yardpolicy.InspectionRule{Gate: shared.GatePreLoad, TemplateID: "reefer-pre-cool", Purposes: []shared.Purpose{shared.PurposeLiveLoad}, TrailerKinds: []shared.TrailerKind{shared.KindReefer}}, true},
	{yardpolicy.InspectionRule{Gate: shared.GatePreDeparture, TemplateID: "seal-check", Purposes: []shared.Purpose{shared.PurposePickup, shared.PurposeDrop}}, true},
	{yardpolicy.InspectionRule{Gate: shared.GateOnDemand, TemplateID: "x"}, false},
	{yardpolicy.InspectionRule{Gate: shared.GatePreDock, TemplateID: "Bad_ID"}, false},
	{yardpolicy.InspectionRule{Gate: shared.GatePreDock, TemplateID: "ok", Purposes: []shared.Purpose{"TOUR"}}, false},
	{yardpolicy.InspectionRule{Gate: shared.GatePreDock, TemplateID: "ok", TrailerKinds: []shared.TrailerKind{"BOAT"}}, false},
}

// drawDeclaration draws a full replacement and the documented first refusal: the scalars, the
// dwell thresholds, the two lists, the inspection rules, the carrier action, then the holding
// spots against the site's known Yard slots.
func drawDeclaration(t *rapid.T) (yardpolicy.DeclareInput, yardpolicy.CarrierAction, error) {
	in, errs := drawScalars(t)
	errs = append(errs, drawDwell(t, &in))
	in.HoldingSpotCodes = ypList(t, "holding", []string{"H1", "H2", "H3", "H9"})
	in.ParkingZoneIDs = ypList(t, "zone", []string{"z1", "z2"})
	errs = append(errs, ypListErr(in.HoldingSpotCodes), ypListErr(in.ParkingZoneIDs), drawRules(t, &in))
	action := in.SuspendedCarrierAction
	if action == "" {
		action = yardpolicy.CarrierNone
	}
	if action != yardpolicy.CarrierNone && action != yardpolicy.CarrierFlag && action != yardpolicy.CarrierReject {
		errs = append(errs, shared.ErrValidation)
	}
	errs = append(errs, unknownSpot(in.HoldingSpotCodes))
	for _, err := range errs {
		if err != nil {
			return in, action, err
		}
	}
	return in, action, nil
}

// drawScalars draws the single-valued fields and their refusals in the documented order:
// lease and seal action, the minimum seal class, the free time.
func drawScalars(t *rapid.T) (yardpolicy.DeclareInput, []error) {
	in := yardpolicy.DeclareInput{
		RequireAppointment:             rapid.Bool().Draw(t, "requireAppointment"),
		LeaseSeconds:                   rapid.SampledFrom([]int{1, 60, 300, 0, -1}).Draw(t, "lease"),
		SealMismatchAction:             rapid.SampledFrom([]yardpolicy.SealAction{yardpolicy.Flag, yardpolicy.Reject, yardpolicy.Reject, "", "SHRUG"}).Draw(t, "sealAction"),
		FreeTimeMinutes:                rapid.SampledFrom([]int{0, 1, 120, -1}).Draw(t, "freeTime"),
		MinimumSealClass:               rapid.SampledFrom([]shared.SealClass{"", shared.SealClassIndicative, shared.SealClassSecurity, shared.SealClassHighSecurity, "Z"}).Draw(t, "minSeal"),
		RequireSecuringBeforeDoorWork:  rapid.Bool().Draw(t, "requireSecuring"),
		AllowHazmatOnUnclassifiedSpots: rapid.Bool().Draw(t, "allowHazmat"),
		SuspendedCarrierAction:         rapid.SampledFrom([]yardpolicy.CarrierAction{"", yardpolicy.CarrierNone, yardpolicy.CarrierFlag, yardpolicy.CarrierReject, "MAYBE"}).Draw(t, "carrierAction"),
		DwellThresholdMinutes:          map[shared.TrailerKind]int64{},
	}
	var errs []error
	if in.LeaseSeconds < 1 || (in.SealMismatchAction != yardpolicy.Flag && in.SealMismatchAction != yardpolicy.Reject) {
		errs = append(errs, shared.ErrValidation)
	}
	if in.MinimumSealClass == "Z" {
		errs = append(errs, shared.ErrInvalidSealClass)
	}
	if in.FreeTimeMinutes < 0 {
		errs = append(errs, shared.ErrValidation)
	}
	return in, errs
}

// drawDwell draws 0..3 per-kind thresholds; an unknown kind or a non-positive one is refused.
func drawDwell(t *rapid.T, in *yardpolicy.DeclareInput) error {
	for range rapid.IntRange(0, 3).Draw(t, "dwellKinds") {
		kind := rapid.SampledFrom([]shared.TrailerKind{shared.KindDryVan, shared.KindReefer, shared.KindContainer, "BOAT"}).Draw(t, "dwellKind")
		in.DwellThresholdMinutes[kind] = rapid.SampledFrom([]int64{1, 720, 1440, 0, -5}).Draw(t, "dwellMinutes")
	}
	for kind, minutes := range in.DwellThresholdMinutes {
		if kind == "BOAT" || minutes < 1 {
			return shared.ErrValidation
		}
	}
	return nil
}

// drawRules draws the required inspections: at most MaxInspectionRules, each one valid.
func drawRules(t *rapid.T, in *yardpolicy.DeclareInput) error {
	n := rapid.IntRange(0, 3).Draw(t, "rules")
	if rapid.IntRange(0, 15).Draw(t, "tooManyRules") == 0 {
		n = yardpolicy.MaxInspectionRules + 1
	}
	ok := n <= yardpolicy.MaxInspectionRules
	for range n {
		r := rapid.SampledFrom(ypRules).Draw(t, "rule")
		if rapid.IntRange(0, 2).Draw(t, "badRule") > 0 && !r.ok {
			r = ypRules[0]
		}
		in.RequiredInspections = append(in.RequiredInspections, r.r)
		ok = ok && r.ok
	}
	if !ok {
		return shared.ErrValidation
	}
	return nil
}

// unknownSpot: a holding spot must be a known Yard slot of the site.
func unknownSpot(codes []string) error {
	for _, code := range codes {
		if strings.TrimSpace(code) != "" && !ypKnownSpots[code] {
			return shared.ErrUnknownLocation
		}
	}
	return nil
}

// ypList draws a list of codes, sometimes with a blank, an overlong or a repeated entry.
func ypList(t *rapid.T, label string, pool []string) []string {
	var out []string
	for range rapid.IntRange(0, 3).Draw(t, label+"s") {
		v := rapid.SampledFrom(pool).Draw(t, label)
		switch rapid.IntRange(0, 11).Draw(t, label+"Fault") {
		case 0:
			v = " "
		case 1:
			v = strings.Repeat("c", 129)
		}
		out = append(out, v)
	}
	return out
}

func ypListErr(list []string) error {
	seen := map[string]bool{}
	for _, v := range list {
		if strings.TrimSpace(v) == "" || len(v) > 128 || seen[v] {
			return shared.ErrValidation
		}
		seen[v] = true
	}
	return nil
}

// Declare replaces the policy; a refusal changes nothing, an acceptance replaces every field
// (a field left out is cleared) and bumps the version by one.
func (h *ypHarness) Declare(t *rapid.T) {
	in, action, want := drawDeclaration(t)
	before := h.p.Snapshot()
	err := h.p.Declare(in, func(code string) bool { return ypKnownSpots[code] })
	if want != nil {
		h.cov.hit("declare-refused")
		if !errors.Is(err, want) {
			t.Fatalf("Declare %+v: %v, the model predicts %v", in, err, want)
		}
		if !reflect.DeepEqual(before, h.p.Snapshot()) {
			t.Fatalf("a refused declaration changed the policy:\n%+v\n%+v", before, h.p.Snapshot())
		}
		return
	}
	if err != nil {
		t.Fatalf("Declare %+v: %v, the model accepts it", in, err)
	}
	h.cov.hit("declare")
	stored := in
	stored.SuspendedCarrierAction = action
	stored.HoldingSpotCodes, stored.ParkingZoneIDs = ypNonNil(in.HoldingSpotCodes), ypNonNil(in.ParkingZoneIDs)
	stored.DwellThresholdMinutes = maps.Clone(in.DwellThresholdMinutes)
	stored.RequiredInspections = ypCloneRules(in.RequiredInspections)
	h.m = ypModel{in: stored, declared: true, version: h.m.version + 1}
	// The policy owns its data: the caller's slices and map no longer reach it.
	if len(in.HoldingSpotCodes) > 0 {
		in.HoldingSpotCodes[0] = "MUTATED"
	}
	in.DwellThresholdMinutes[shared.KindFlatbed] = 99
	if len(in.RequiredInspections) > 0 {
		in.RequiredInspections[0].TemplateID = "mutated"
		in.RequiredInspections[0].Purposes = append(in.RequiredInspections[0].Purposes[:0:0], "MUTATED")
	}
}

func ypNonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}

func ypCloneRules(in []yardpolicy.InspectionRule) []yardpolicy.InspectionRule {
	out := make([]yardpolicy.InspectionRule, 0, len(in))
	for _, r := range in {
		r.Purposes, r.TrailerKinds = slices.Clone(r.Purposes), slices.Clone(r.TrailerKinds)
		out = append(out, r)
	}
	return out
}

// Advance declares a well-formed policy with an inspection rule for every gate.
func (h *ypHarness) Advance(t *rapid.T) {
	in := ypDefault()
	in.LeaseSeconds = rapid.SampledFrom([]int{1, 90}).Draw(t, "lease")
	in.SuspendedCarrierAction = rapid.SampledFrom([]yardpolicy.CarrierAction{yardpolicy.CarrierFlag, yardpolicy.CarrierReject}).Draw(t, "carrierAction")
	in.HoldingSpotCodes = []string{"H1"}
	in.RequiredInspections = []yardpolicy.InspectionRule{ypRules[0].r, ypRules[1].r, ypRules[2].r}
	if err := h.p.Declare(in, func(code string) bool { return ypKnownSpots[code] }); err != nil {
		t.Fatalf("Declare a well-formed policy: %v", err)
	}
	h.cov.hit("declare")
	h.m = ypModel{in: in, declared: true, version: h.m.version + 1}
	h.m.in.RequiredInspections = ypCloneRules(in.RequiredInspections)
}

// InspectionRules: the rules of a gate that cover the trailer (empty purposes or kinds cover
// every one), in declaration order.
func (h *ypHarness) InspectionRules(t *rapid.T) {
	gate := rapid.SampledFrom([]shared.Gate{shared.GatePreDock, shared.GatePreLoad, shared.GatePreDeparture, shared.GateOnDemand}).Draw(t, "gate")
	purpose := rapid.SampledFrom([]shared.Purpose{shared.PurposeLiveLoad, shared.PurposePickup, shared.PurposeDrop, shared.PurposeLiveUnload}).Draw(t, "purpose")
	kind := rapid.SampledFrom([]shared.TrailerKind{shared.KindReefer, shared.KindDryVan}).Draw(t, "kind")
	var want []yardpolicy.InspectionRule
	for _, r := range h.m.in.RequiredInspections {
		if r.Gate == gate && (len(r.Purposes) == 0 || slices.Contains(r.Purposes, purpose)) && (len(r.TrailerKinds) == 0 || slices.Contains(r.TrailerKinds, kind)) {
			want = append(want, r)
		}
	}
	got := h.p.InspectionRules(gate, purpose, kind)
	if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Fatalf("InspectionRules(%s, %s, %s) = %+v, the model says %+v", gate, purpose, kind, got, want)
	}
	if len(want) > 0 {
		h.cov.hit("rules-match")
		got[0].TemplateID = "mutated" // a copy: the policy is not changed through it
	}
}

// check: the policy reads as the model, its getters hand out copies, and the persisted form
// restores to the same policy.
func (h *ypHarness) check(t *rapid.T) {
	p, m := h.p, h.m
	got := ypView{
		site: p.SiteID(), requireAppt: p.RequireAppointment(), lease: p.Lease(), seal: p.SealMismatchAction(), freeTime: p.FreeTimeMinutes(),
		minSeal: p.MinimumSealClass(), requireSecure: p.RequireSecuringBeforeDoorWork(), allowHazmat: p.AllowHazmatOnUnclassifiedSpots(),
		carrier: p.SuspendedCarrierAction(), declared: p.Declared(), version: p.Version(),
		holding: p.HoldingSpotCodes(), zones: p.ParkingZoneIDs(), rules: p.RequiredInspections(), dwell: map[shared.TrailerKind]int64{},
	}
	want := ypView{
		site: "WH1", requireAppt: m.in.RequireAppointment, lease: time.Duration(m.in.LeaseSeconds) * time.Second, seal: m.in.SealMismatchAction,
		freeTime: m.in.FreeTimeMinutes, minSeal: m.in.MinimumSealClass, requireSecure: m.in.RequireSecuringBeforeDoorWork,
		allowHazmat: m.in.AllowHazmatOnUnclassifiedSpots, carrier: m.in.SuspendedCarrierAction, declared: m.declared, version: m.version,
		holding: m.in.HoldingSpotCodes, zones: m.in.ParkingZoneIDs, rules: m.in.RequiredInspections, dwell: map[shared.TrailerKind]int64{},
	}
	for _, k := range append(slices.Clone(shared.TrailerKinds), "BOAT") {
		got.dwell[k], want.dwell[k] = p.DwellThreshold(k), m.in.DwellThresholdMinutes[k]
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("policy %+v, model %+v", got, want)
	}
	if spots := p.HoldingSpotCodes(); len(spots) > 0 {
		spots[0] = "MUTATED"
	}
	s := p.Snapshot()
	back, err := yardpolicy.Restore(s)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a policy the commands produced: %v\n%+v", err, s)
	}
	if !reflect.DeepEqual(back.Snapshot(), s) {
		t.Fatalf("Snapshot/Restore round trip changed the policy:\n%+v\n%+v", s, back.Snapshot())
	}
}

// ypView is what the getters say, compared as a whole with the model.
type ypView struct {
	site                                              string
	requireAppt, requireSecure, allowHazmat, declared bool
	lease                                             time.Duration
	seal                                              yardpolicy.SealAction
	freeTime                                          int
	minSeal                                           shared.SealClass
	carrier                                           yardpolicy.CarrierAction
	version                                           int64
	holding, zones                                    []string
	rules                                             []yardpolicy.InspectionRule
	dwell                                             map[shared.TrailerKind]int64
}

func runPolicyModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		p, err := yardpolicy.Default("WH1")
		if err != nil {
			rt.Fatalf("Default: %v", err)
		}
		h := &ypHarness{cov: cov, p: p, m: ypModel{in: ypDefault(), version: 1}}
		cov.repeat(rt, map[string]func(*rapid.T){
			"declare": h.Declare, "advance": h.Advance, "inspectionRules": h.InspectionRules,
		}, h.check, h.state)
	})
}

// TestPolicyModelProp: any sequence of declarations, valid and invalid, and rule look-ups agrees
// with the model: a refused declaration is the documented error and changes nothing, an
// accepted one replaces the whole policy at version+1 and owns its data, and every reachable
// policy survives Snapshot/Restore.
func TestPolicyModelProp(t *testing.T) { runPolicyModel(t, nil) }

// TestPolicyModelPropCoverage: the generators reach both outcomes and both states.
func TestPolicyModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runPolicyModel(t, cov)
	cov.require(t, []string{"declare", "declare-refused", "rules-match"}, "DEFAULT", "DECLARED")
}

// TestDefaultRefusesABlankSiteProp: Default needs a site code of 1..64 characters with no NUL.
func TestDefaultRefusesABlankSiteProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		site := rapid.SampledFrom([]string{"", " ", "\t", "W\x00", strings.Repeat("w", 65), "WH1", strings.Repeat("w", 64)}).Draw(rt, "site")
		p, err := yardpolicy.Default(site)
		ok := strings.TrimSpace(site) != "" && len(site) <= 64 && !strings.ContainsRune(site, 0)
		if ok != (err == nil) || (!ok && !errors.Is(err, shared.ErrValidation)) || (ok && (p.SiteID() != site || p.Declared() || p.Version() != 1)) {
			rt.Fatalf("Default(%q) = (%v, %v), want accepted=%v", site, p, err, ok)
		}
	})
}
