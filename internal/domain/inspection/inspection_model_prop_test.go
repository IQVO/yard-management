package inspection_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/inspection"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
)

var imT0 = time.Date(2026, 11, 5, 14, 0, 0, 0, time.UTC)

// imItem is the model's view of one checklist line.
type imItem struct {
	code     string
	required bool
	allowNA  bool
	hold     trailer.HoldReason // as the template states it ("" = QUALITY)
	result   inspection.Result
	note     string
	evidence []string
}

// imTemplates are the checklists the model opens; the second one is a single required item
// so a quick PASSED or FAILED is common.
var imTemplates = [][]inspection.TemplateItem{
	{
		{Code: "brakes", Text: "Brakes work.", Required: true, HoldReason: trailer.HoldDamaged},
		{Code: "reefer-unit", Text: "Reefer unit is sound.", Required: true, AllowNotApplicable: true, HoldReason: trailer.HoldSecurity},
		{Code: "seal", Text: "Seal is intact.", Required: true, HoldReason: trailer.HoldSealBroken},
		{Code: "paint", Text: "Paint is fine.", AllowNotApplicable: true, HoldReason: trailer.HoldSecurity},
		{Code: "mudflaps", Text: "Mud flaps."},
	},
	{{Code: "floor", Text: "Floor is clean.", Required: true}},
}

// imSeverity is the documented order of the one hold a failure places: SECURITY, SEAL_BROKEN,
// DAMAGED, QUALITY, NOT_FOUND.
var imSeverity = []trailer.HoldReason{trailer.HoldSecurity, trailer.HoldSealBroken, trailer.HoldDamaged, trailer.HoldQuality, trailer.HoldNotFound}

type imModel struct {
	id        string
	status    inspection.Status
	items     []imItem
	gate      shared.Gate
	grade     inspection.ConditionGrade
	completed time.Time
	version   int64
	// templateID and templateVersion are the template the inspection was opened from.
	templateID      string
	templateVersion int
}

type imHarness struct {
	cov   *modelCoverage
	in    *inspection.Inspection
	m     imModel
	clock time.Time
	seq   int
}

func (h *imHarness) now() time.Time {
	h.clock = h.clock.Add(2 * time.Minute)
	return h.clock
}

func (h *imHarness) state() string {
	if h.in == nil {
		return "NONE"
	}
	return string(h.m.status)
}

// Open starts following a fresh inspection of a drawn template and gate.
func (h *imHarness) Open(t *rapid.T) {
	h.seq++
	idx := rapid.IntRange(0, len(imTemplates)-1).Draw(t, "template")
	tpl, err := inspection.Publish(inspection.PublishInput{ID: "tpl-" + string(rune('a'+idx)), Version: 1 + idx, Title: "Check", Items: imTemplates[idx], At: imT0})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	id := rapid.SampledFrom([]string{"insp-" + string(rune('a'+h.seq%26)), "", strings.Repeat("i", 65)}).Draw(t, "id")
	gate := rapid.SampledFrom([]shared.Gate{shared.GatePreDock, shared.GatePreLoad, shared.GatePreDeparture, shared.GateOnDemand, "AT_LUNCH"}).Draw(t, "gate")
	performer := rapid.SampledFrom([]string{"", "emp-7", strings.Repeat("p", 65)}).Draw(t, "performer")
	noTemplate := rapid.IntRange(0, 9).Draw(t, "noTemplate") == 0
	in := inspection.OpenInput{ID: id, SiteID: "WH1", TrailerID: "trl-1", VisitID: "visit-1", Template: tpl, Gate: gate, PerformerRef: performer, At: h.now()}
	if noTemplate {
		in.Template = nil
	}
	got, err := inspection.Open(in)
	var want error
	switch {
	case strings.TrimSpace(id) == "" || len(id) > 64 || len(performer) > 64:
		want = shared.ErrValidation
	case noTemplate:
		want = inspection.ErrUnknownTemplate
	case gate == "AT_LUNCH":
		want = shared.ErrValidation
	}
	if want != nil {
		h.cov.hit("open-refused")
		if !errors.Is(err, want) || got != nil {
			t.Fatalf("Open %+v: (%v, %v), the model predicts %v", in, got, err, want)
		}
		return
	}
	if err != nil {
		t.Fatalf("Open: %v, the model accepts it", err)
	}
	h.cov.hit("open")
	if evs := got.PullEvents(); len(evs) != 0 {
		t.Fatalf("Open raised %d events, want none", len(evs))
	}
	items := make([]imItem, 0, len(imTemplates[idx]))
	for _, ti := range imTemplates[idx] {
		items = append(items, imItem{code: ti.Code, required: ti.Required, allowNA: ti.AllowNotApplicable, hold: ti.HoldReason, evidence: []string{}})
	}
	h.in, h.m = got, imModel{id: id, status: inspection.StatusOpen, items: items, gate: gate, version: 1, templateID: tpl.ID(), templateVersion: tpl.Version()}
}

func (h *imHarness) need(t *rapid.T) {
	if h.in == nil {
		t.Skip("no inspection open yet")
	}
}

func (h *imHarness) item(code string) int {
	for i, it := range h.m.items {
		if it.code == code {
			return i
		}
	}
	return -1
}

func (h *imHarness) refused(t *rapid.T, what string, err, want error, before inspection.Snapshot) {
	if !errors.Is(err, want) {
		t.Fatalf("%s on %s: %v, the model predicts %v", what, h.m.status, err, want)
	}
	if evs := h.in.PullEvents(); len(evs) != 0 || !reflect.DeepEqual(before, h.in.Snapshot()) {
		t.Fatalf("%s refused (%v) but changed the inspection or raised %d events", what, err, len(evs))
	}
}

func drawEvidence(t *rapid.T) ([]string, bool) {
	switch rapid.IntRange(0, 9).Draw(t, "evidenceShape") {
	case 0:
		refs := make([]string, 21)
		for i := range refs {
			refs[i] = "photo-" + string(rune('a'+i))
		}
		return refs, false
	case 1:
		return []string{"photo-a", "photo-a"}, false
	case 2:
		return []string{" "}, false
	case 3:
		return []string{strings.Repeat("e", 257)}, false
	case 4:
		refs := make([]string, 20)
		for i := range refs {
			refs[i] = "photo-" + string(rune('a'+i))
		}
		return refs, true
	}
	return []string{"photo-1", strings.Repeat("e", 256)}[:rapid.IntRange(0, 2).Draw(t, "refs")], true
}

// RecordItem records (or replaces) one result while the inspection is OPEN.
func (h *imHarness) RecordItem(t *rapid.T) {
	h.need(t)
	codes := []string{"ghost"}
	for _, it := range h.m.items {
		codes = append(codes, it.code, it.code)
	}
	code := rapid.SampledFrom(codes).Draw(t, "item")
	result := rapid.SampledFrom([]inspection.Result{inspection.ResultPass, inspection.ResultPass, inspection.ResultFail, inspection.ResultNotApplicable, inspection.ResultPending, "MAYBE"}).Draw(t, "result")
	note := rapid.SampledFrom([]string{"", "scratched", strings.Repeat("n", 500), strings.Repeat("n", 501), "n\x00"}).Draw(t, "note")
	evidence, evidenceOK := drawEvidence(t)
	idx := h.item(code)
	label, want := h.predictRecord(idx, result, note, evidenceOK)
	before := h.in.Snapshot()
	err := h.in.RecordItem(code, inspection.ItemRecord{Result: result, Note: note, EvidenceRefs: evidence})
	h.cov.hit(label)
	if want != nil {
		h.refused(t, "RecordItem", err, want, before)
		return
	}
	if err != nil {
		t.Fatalf("RecordItem(%q, %s): %v, the model accepts it", code, result, err)
	}
	if evs := h.in.PullEvents(); len(evs) != 0 {
		t.Fatalf("RecordItem raised %d events, want none", len(evs))
	}
	h.m.items[idx].result, h.m.items[idx].note, h.m.items[idx].evidence = result, note, append([]string{}, evidence...)
	h.m.version++
	if len(evidence) > 0 {
		evidence[0] = "mutated" // the inspection owns a copy
	}
}

// predictRecord is the documented order of the item rules: only while OPEN, a known item, a
// recordable result, NOT_APPLICABLE only where the template allows it, then the note and the
// evidence references.
func (h *imHarness) predictRecord(idx int, result inspection.Result, note string, evidenceOK bool) (string, error) {
	switch {
	case h.m.status != inspection.StatusOpen:
		return "record-closed", inspection.ErrInspectionClosed
	case idx < 0:
		return "record-unknown", inspection.ErrUnknownItem
	case result != inspection.ResultPass && result != inspection.ResultFail && result != inspection.ResultNotApplicable:
		return "record-invalid", shared.ErrValidation
	case result == inspection.ResultNotApplicable && !h.m.items[idx].allowNA:
		return "record-na-refused", inspection.ErrNotApplicableNotAllowed
	case len(note) > 500 || strings.ContainsRune(note, 0) || !evidenceOK:
		return "record-invalid", shared.ErrValidation
	}
	return "record", nil
}

// Complete ends the inspection: FAILED when a required item failed, PASSED otherwise; it needs
// every required item recorded and is final.
func (h *imHarness) Complete(t *rapid.T) {
	h.need(t)
	grade := rapid.SampledFrom([]inspection.ConditionGrade{inspection.GradeNone, inspection.GradeClean, inspection.GradeDamaged, inspection.GradeOdour, "SPARKLING"}).Draw(t, "grade")
	holdable := rapid.Bool().Draw(t, "holdable")
	now := h.now()
	if rapid.IntRange(0, 11).Draw(t, "noTime") == 0 {
		now = time.Time{}
	}
	var want error
	label := "complete"
	switch {
	case h.m.status != inspection.StatusOpen:
		want, label = inspection.ErrInspectionClosed, "complete-closed"
	case grade == "SPARKLING" || now.IsZero():
		want, label = shared.ErrValidation, "complete-invalid"
	case h.pending():
		want, label = inspection.ErrRequiredItemPending, "complete-pending"
	}
	before := h.in.Snapshot()
	err := h.in.Complete(inspection.CompleteInput{Grade: grade, At: now, TrailerHoldable: holdable})
	if want != nil {
		h.cov.hit(label)
		h.refused(t, "Complete", err, want, before)
		return
	}
	if err != nil {
		t.Fatalf("Complete: %v, the model accepts it", err)
	}
	h.m.status, h.m.grade, h.m.completed, h.m.version = inspection.StatusPassed, grade, now, h.m.version+1
	if h.failedRequired() {
		h.m.status = inspection.StatusFailed
	}
	h.cov.hit("complete-" + strings.ToLower(string(h.m.status)))
	h.checkCompletedEvents(t, holdable)
}

func (h *imHarness) pending() bool {
	for _, it := range h.m.items {
		if it.required && it.result == inspection.ResultPending {
			return true
		}
	}
	return false
}

func (h *imHarness) failedRequired() bool {
	for _, it := range h.m.items {
		if it.required && it.result == inspection.ResultFail {
			return true
		}
	}
	return false
}

func (h *imHarness) checkCompletedEvents(t *rapid.T, holdable bool) {
	failed := []string{}
	failedItems := []inspection.FailedItem{}
	for _, it := range h.m.items {
		if it.result == inspection.ResultFail {
			failed = append(failed, it.code)
			failedItems = append(failedItems, inspection.FailedItem{ItemCode: it.code, Note: imStr(it.note), Required: it.required})
		}
	}
	tpl := h.in.TemplateID()
	want := []shared.Event{inspection.InspectionCompleted{
		Header: shared.NewHeader("inspection", "InspectionCompleted", h.m.id, h.m.completed), InspectionID: h.m.id, SiteID: "WH1", TrailerID: "trl-1",
		VisitID: imStr("visit-1"), TemplateID: tpl, TemplateVersion: h.m.templateVersion, Gate: string(h.m.gate), Outcome: string(h.m.status),
		ConditionGrade: imStr(string(h.m.grade)), CompletedAt: h.m.completed.UTC().Format(time.RFC3339), FailedItemCodes: failed,
	}}
	if h.m.status == inspection.StatusFailed {
		want = append(want, inspection.InspectionFailed{
			Header: shared.NewHeader("inspection", "InspectionFailed", h.m.id, h.m.completed), InspectionID: h.m.id, SiteID: "WH1", TrailerID: "trl-1",
			TemplateID: tpl, Gate: string(h.m.gate), FailedItems: failedItems, FailedAt: h.m.completed.UTC().Format(time.RFC3339), HoldPlaced: holdable,
		})
	}
	if evs := h.in.PullEvents(); !reflect.DeepEqual(evs, want) {
		t.Fatalf("Complete raised %+v, the model predicts %+v", evs, want)
	}
}

func imStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// holdReason is the model's hold of a FAILED inspection: the most severe reason among the
// failed required items (an item without one is QUALITY); none otherwise.
func (h *imHarness) holdReason() trailer.HoldReason {
	if h.m.status != inspection.StatusFailed {
		return ""
	}
	for _, reason := range imSeverity {
		for _, it := range h.m.items {
			r := it.hold
			if r == "" {
				r = trailer.HoldQuality
			}
			if it.required && it.result == inspection.ResultFail && r == reason {
				return reason
			}
		}
	}
	return trailer.HoldQuality
}

// Advance records the next pending item (PASS, or FAIL now and then) and completes once
// nothing required is pending, so both final states are reached in most runs.
func (h *imHarness) Advance(t *rapid.T) {
	if h.in == nil || h.m.status != inspection.StatusOpen {
		h.Open(t)
		return
	}
	for i, it := range h.m.items {
		if it.result == inspection.ResultPending && it.required {
			result := inspection.ResultPass
			if rapid.IntRange(0, 3).Draw(t, "fail") == 0 {
				result = inspection.ResultFail
			}
			if err := h.in.RecordItem(it.code, inspection.ItemRecord{Result: result}); err != nil {
				t.Fatalf("RecordItem(%q, %s) on an open inspection: %v", it.code, result, err)
			}
			h.cov.hit("record")
			h.m.items[i].result, h.m.items[i].note, h.m.items[i].evidence = result, "", []string{}
			h.m.version++
			return
		}
	}
	h.Complete(t)
}

// check: the inspection reads as the model and its persisted form restores to the same one.
func (h *imHarness) check(t *rapid.T) {
	if h.in == nil {
		return
	}
	in, m := h.in, h.m
	s := in.Snapshot()
	got := imView{id: in.ID(), status: in.Status(), gate: in.Gate(), version: in.Version(), hold: in.HoldReason(), grade: s.Grade,
		completed: s.CompletedAt, template: in.TemplateID(), templateVersion: s.TemplateVersion}
	want := imView{id: m.id, status: m.status, gate: m.gate, version: m.version, hold: h.holdReason(), grade: m.grade,
		completed: m.completed, template: m.templateID, templateVersion: m.templateVersion}
	for _, it := range s.Items {
		got.items = append(got.items, imItem{code: it.Code, required: it.Required, allowNA: it.AllowNotApplicable, result: it.Result, note: it.Note, evidence: it.EvidenceRefs})
	}
	for _, it := range m.items {
		it.hold = ""
		want.items = append(want.items, it)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("inspection %+v, model %+v", got, want)
	}
	back, err := inspection.Restore(s)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused an inspection the commands produced: %v\n%+v", err, s)
	}
	if !reflect.DeepEqual(back.Snapshot(), s) {
		t.Fatalf("Snapshot/Restore round trip changed the inspection:\n%+v\n%+v", s, back.Snapshot())
	}
}

// imView is what the inspection says about itself, compared as a whole with the model.
type imView struct {
	id, template    string
	status          inspection.Status
	gate            shared.Gate
	version         int64
	hold            trailer.HoldReason
	grade           inspection.ConditionGrade
	completed       time.Time
	templateVersion int
	items           []imItem
}

func runInspectionModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		h := &imHarness{cov: cov, clock: imT0}
		cov.repeat(rt, map[string]func(*rapid.T){
			"open": h.Open, "record": h.RecordItem, "complete": h.Complete, "advance": h.Advance,
		}, h.check, h.state)
	})
}

// TestInspectionModelProp: random open / record / complete sequences, legal and illegal for the
// current state, agree with the model: each refusal is the documented error and changes
// nothing, a completion is PASSED or FAILED exactly as the required results say, raises the
// predicted events and names the most severe hold; every reachable inspection survives
// Snapshot/Restore.
func TestInspectionModelProp(t *testing.T) { runInspectionModel(t, nil) }

// TestInspectionModelPropCoverage: the generators reach every outcome and every state.
func TestInspectionModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runInspectionModel(t, cov)
	cov.require(t, []string{
		"open", "open-refused", "record", "record-closed", "record-unknown", "record-invalid", "record-na-refused",
		"complete-passed", "complete-failed", "complete-closed", "complete-invalid", "complete-pending",
	}, string(inspection.StatusOpen), string(inspection.StatusPassed), string(inspection.StatusFailed))
}

// TestJudgeLatestDecidesProp: Judge is answered by the latest completed inspection of the
// template made for the gate (a reference oracle scanning from the end): none is
// ErrInspectionRequired, FAILED is ErrInspectionFailed, PASSED opens the gate; records of other
// templates or gates never matter.
func TestJudgeLatestDecidesProp(t *testing.T) {
	gates := []shared.Gate{shared.GatePreDock, shared.GatePreLoad, shared.GatePreDeparture, shared.GateOnDemand}
	rapid.Check(t, func(rt *rapid.T) {
		var records []inspection.Record
		for i := range rapid.IntRange(0, 6).Draw(rt, "records") {
			records = append(records, inspection.Record{
				InspectionID: "insp-" + string(rune('a'+i)), TemplateID: rapid.SampledFrom([]string{"tpl-a", "tpl-b"}).Draw(rt, "template"),
				Gate: rapid.SampledFrom(gates).Draw(rt, "gate"), Status: rapid.SampledFrom([]inspection.Status{inspection.StatusPassed, inspection.StatusFailed}).Draw(rt, "status"),
			})
		}
		gate, tpl := rapid.SampledFrom(gates).Draw(rt, "askGate"), rapid.SampledFrom([]string{"tpl-a", "tpl-b"}).Draw(rt, "askTemplate")
		want := inspection.ErrInspectionRequired
		for i := len(records) - 1; i >= 0; i-- {
			if records[i].TemplateID == tpl && records[i].Gate == gate {
				want = nil
				if records[i].Status == inspection.StatusFailed {
					want = inspection.ErrInspectionFailed
				}
				break
			}
		}
		err := inspection.Judge(gate, tpl, records)
		if (want == nil) != (err == nil) || (want != nil && !errors.Is(err, want)) {
			rt.Fatalf("Judge(%s, %s, %+v) = %v, want %v", gate, tpl, records, err, want)
		}
		other := append([]inspection.Record{}, records...)
		other = append(other, inspection.Record{InspectionID: "noise", TemplateID: "tpl-z", Gate: gate, Status: inspection.StatusFailed})
		if err2 := inspection.Judge(gate, tpl, other); (err2 == nil) != (err == nil) {
			rt.Fatalf("a record of another template changed the answer: %v -> %v", err, err2)
		}
	})
}

// TestTemplateRoundTripProp: a published template restores from its snapshot to the same
// content (SameContent), defaults a missing hold reason to QUALITY, and a republication with
// any other title or items is not the same content.
func TestTemplateRoundTripProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		var items []inspection.TemplateItem
		for i := range rapid.IntRange(1, 5).Draw(rt, "items") {
			items = append(items, inspection.TemplateItem{
				Code: "item-" + string(rune('a'+i)), Text: "Check it.", Required: rapid.Bool().Draw(rt, "required"),
				AllowNotApplicable: rapid.Bool().Draw(rt, "na"), HoldReason: rapid.SampledFrom([]trailer.HoldReason{"", trailer.HoldDamaged, trailer.HoldSecurity}).Draw(rt, "hold"),
			})
		}
		version := rapid.SampledFrom([]int{1, 2, 1_000_000}).Draw(rt, "version")
		tpl, err := inspection.Publish(inspection.PublishInput{ID: "yard-entry", Version: version, Title: "Entry", Items: items, At: imT0})
		if err != nil {
			rt.Fatalf("Publish: %v", err)
		}
		imCheckDefaultHolds(rt, items, tpl.Items())
		back, err := inspection.RestoreTemplate(tpl.Snapshot())
		if err != nil || !back.SameContent(tpl) || back.ID() != tpl.ID() || back.Version() != version || !back.PublishedAt().Equal(imT0) || back.BuiltIn() {
			rt.Fatalf("RestoreTemplate(Snapshot()) = (%+v, %v), want the same template", back, err)
		}
		other, err := inspection.Publish(inspection.PublishInput{ID: "yard-entry", Version: version, Title: "Entry 2", Items: items, At: imT0})
		if err != nil || other.SameContent(tpl) {
			rt.Fatalf("a republication with another title is the same content (%v)", err)
		}
		changed := append([]inspection.TemplateItem{}, items...)
		k := rapid.IntRange(0, len(changed)-1).Draw(rt, "change")
		changed[k].Required = !changed[k].Required
		other, err = inspection.Publish(inspection.PublishInput{ID: "yard-entry", Version: version, Title: "Entry", Items: changed, At: imT0})
		if err != nil || other.SameContent(tpl) {
			rt.Fatalf("a republication with item %d changed is the same content (%v)", k, err)
		}
	})
}

// imCheckDefaultHolds: a published item keeps its hold reason, QUALITY when it named none.
func imCheckDefaultHolds(t *rapid.T, in, out []inspection.TemplateItem) {
	for i, it := range out {
		want := in[i].HoldReason
		if want == "" {
			want = trailer.HoldQuality
		}
		if it.HoldReason != want {
			t.Fatalf("item %d hold %q, want %q (QUALITY when none)", i, it.HoldReason, want)
		}
	}
}
