package yardmove_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
)

// mmModel is the independent model of one move: its documented state, who drives it, its
// route, the lease holder, the lease end, the claim instant and the version.
type mmModel struct {
	state    yardmove.State
	driver   bool
	from, to shared.Location
	actual   shared.Location
	holder   string
	expires  time.Time
	claimed  time.Time
	version  int64
	id, site string
}

// mmHarness fires random commands, legal and illegal for the current state, at one move and
// checks every return value, error and event against the model.
type mmHarness struct {
	cov   *modelCoverage
	mv    *yardmove.Move
	m     mmModel
	clock time.Time
	seq   int
}

func (h *mmHarness) now() time.Time {
	h.clock = h.clock.Add(time.Duration(30+h.seq%4*30) * time.Second)
	return h.clock
}

func (h *mmHarness) state() string {
	if h.mv == nil {
		return "NONE"
	}
	return string(h.m.state)
}

// expect compares err with the model's prediction. A predicted refusal must be the documented
// error and leave the move and its pending events unchanged; a predicted acceptance must raise
// exactly one event of the given name at version+1. It returns the event of an acceptance.
func (h *mmHarness) expect(t *rapid.T, what string, err, want error, before yardmove.Snapshot, evName string, at time.Time) shared.Event {
	evs := h.mv.PullEvents()
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s on %+v: %v, the model predicts %v", what, h.m, err, want)
	case want != nil:
		if len(evs) != 0 || !reflect.DeepEqual(before, h.mv.Snapshot()) {
			t.Fatalf("%s refused (%v) but changed the move or raised %d event(s)", what, err, len(evs))
		}
		return nil
	case err != nil:
		t.Fatalf("%s on %+v: %v, the model accepts it", what, h.m, err)
	}
	h.m.version++
	if len(evs) != 1 || evs[0].EventName() != evName || evs[0].Entity() != "yardmove" || evs[0].AggregateID() != h.m.id ||
		!evs[0].OccurredAt().Equal(at) || h.mv.Version() != h.m.version {
		t.Fatalf("%s accepted: events %+v version %d, want one %s of %s at %v, v%d", what, evs, h.mv.Version(), evName, h.m.id, at, h.m.version)
	}
	return evs[0]
}

// mmRoute is a request route with the refusal the documented rules predict.
type mmRoute struct {
	from, to shared.Location
	reason   yardmove.Reason
	bad      bool
	badFrom  bool // only the origin is wrong: a visiting driver's move drops it
}

var mmRoutes = []mmRoute{
	{from: spot1, to: door1, reason: yardmove.ToDoor},
	{from: door1, to: spot2, reason: yardmove.FromDoor},
	{from: spot1, to: spot2, reason: yardmove.Relocate},
	{from: shared.Location{}, to: spot1, reason: yardmove.ToSpot},
	{from: spot2, to: spot1, reason: yardmove.ToHolding},
	{from: spot1, to: spot2, reason: yardmove.ToDoor, bad: true},           // TO_DOOR needs a door
	{from: spot1, to: door1, reason: yardmove.Relocate, bad: true},         // a door needs TO_DOOR
	{from: spot1, to: shared.Location{Kind: "LANE", Code: "x"}, bad: true}, // unknown kind
	{from: spot1, to: shared.Location{Kind: shared.Spot, Code: " "}, bad: true},
	{from: shared.Location{Kind: shared.Spot}, to: spot2, reason: yardmove.Relocate, badFrom: true},
	{from: spot1, to: spot2, reason: "SIDEWAYS", bad: true},
}

// Request starts following a fresh move. A visiting driver's move starts at the gate (From
// zero) and is created CLAIMED; a hostler's waits REQUESTED.
func (h *mmHarness) Request(t *rapid.T) {
	h.seq++
	in, bad := h.drawRequest(t)
	mv, err := yardmove.Request(in)
	id, r, performer, band, appt, at := in.ID, mmRoute{from: in.From, to: in.To, reason: in.Reason}, in.Performer, in.Priority.Band, in.AppointmentID, in.At
	if bad {
		h.cov.hit("request-refused")
		if !errors.Is(err, shared.ErrValidation) || mv != nil {
			t.Fatalf("Request %+v %s band %d: (%v, %v), want a validation error", r, performer, band, mv, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Request %+v %s: %v, the model accepts it", r, performer, err)
	}
	driver := performer == yardmove.VisitingDriver
	h.mv, h.m = mv, mmModel{state: yardmove.Requested, driver: driver, from: r.from, to: r.to, version: 1, id: id, site: "WH1"}
	if driver {
		h.cov.hit("request-driver")
		h.m.state, h.m.claimed = yardmove.Claimed, at
	} else {
		h.cov.hit("request-hostler")
	}
	wantEv := yardmove.YardMoveRequested{
		Header: shared.NewHeader("yardmove", "YardMoveRequested", id, at), MoveID: id, SiteID: "WH1", TrailerID: "trl-1", Performer: performer,
		FromLocation: r.from.Ptr(), ToLocation: r.to, Reason: r.reason, AppointmentID: mmOpt(appt), Version: 1,
	}
	if evs := mv.PullEvents(); !reflect.DeepEqual(evs, []shared.Event{wantEv}) {
		t.Fatalf("Request raised %+v, the model predicts %+v", evs, wantEv)
	}
}

// drawRequest draws a request and whether the documented rules refuse it. Every argument is
// valid most of the time and broken now and then, so both the refusals and the deep states are
// reached at rapid's default 100 checks.
func (h *mmHarness) drawRequest(t *rapid.T) (yardmove.RequestInput, bool) {
	id := "mv-" + string(rune('a'+h.seq%26))
	if rapid.IntRange(0, 7).Draw(t, "badID") == 0 {
		id = rapid.SampledFrom([]string{"", " ", strings.Repeat("m", 65)}).Draw(t, "id")
	}
	r := rapid.SampledFrom(mmRoutes[:5]).Draw(t, "route")
	if rapid.IntRange(0, 4).Draw(t, "badRoute") == 0 {
		r = rapid.SampledFrom(mmRoutes[5:]).Draw(t, "route")
	}
	performer := rapid.SampledFrom([]yardmove.Performer{yardmove.Hostler, yardmove.Hostler, yardmove.VisitingDriver, "ROBOT"}).Draw(t, "performer")
	band := rapid.SampledFrom([]int{1, 5, 9, 1, 5, 9, 0, 10}).Draw(t, "band")
	appt := rapid.SampledFrom([]string{"", "appt-1", "", "appt-1", strings.Repeat("a", 65)}).Draw(t, "appointment")
	at := h.now()
	if rapid.IntRange(0, 15).Draw(t, "noTime") == 0 {
		at = time.Time{}
	}
	if performer == yardmove.VisitingDriver && rapid.IntRange(0, 4).Draw(t, "driverFrom") > 0 {
		r.from = shared.Location{}
	}
	in := yardmove.RequestInput{
		ID: id, SiteID: "WH1", TrailerID: "trl-1", AppointmentID: appt, Performer: performer, From: r.from, To: r.to,
		Reason: r.reason, Priority: yardmove.Priority{Band: band}, At: at,
	}
	return in, mmBadFields(in) || mmBadRoute(r, performer)
}

// mmBadFields: ids 1..64 characters, an appointment of at most 64, a known performer, a band
// 1..9 and a request time.
func mmBadFields(in yardmove.RequestInput) bool {
	validPerformer := in.Performer == yardmove.Hostler || in.Performer == yardmove.VisitingDriver
	return shared.IsBlank(in.ID) || len(in.ID) > 64 || len(in.AppointmentID) > 64 || !validPerformer ||
		in.Priority.Band < 1 || in.Priority.Band > 9 || in.At.IsZero()
}

// mmBadRoute: a route the table marks bad, a bad origin, or a visiting driver's move that does
// not start at the gate.
func mmBadRoute(r mmRoute, performer yardmove.Performer) bool {
	return r.bad || (r.badFrom && !r.from.IsZero()) || (performer == yardmove.VisitingDriver && !r.from.IsZero())
}

func (h *mmHarness) need(t *rapid.T) {
	if h.mv == nil {
		t.Skip("no move yet")
	}
}

// Claim leases a REQUESTED hostler move.
func (h *mmHarness) Claim(t *rapid.T) {
	h.need(t)
	hostler := rapid.SampledFrom([]string{"h-1", "h-2", "", "  ", strings.Repeat("x", 64), strings.Repeat("x", 65)}).Draw(t, "hostler")
	lease := rapid.SampledFrom([]time.Duration{-time.Minute, 0, time.Second, time.Minute, 5 * time.Minute}).Draw(t, "lease")
	now := h.now()
	var want error
	switch {
	case h.m.state != yardmove.Requested || h.m.driver:
		want = shared.ErrIllegalTransition
		h.cov.hit("claim-illegal")
	case shared.IsBlank(hostler) || len(hostler) > 64 || lease <= 0:
		want = shared.ErrValidation
		h.cov.hit("claim-invalid")
	default:
		h.cov.hit("claim")
	}
	before := h.mv.Snapshot()
	err := h.mv.Claim(hostler, now, lease)
	e := h.expect(t, "Claim", err, want, before, "YardMoveClaimed", now)
	if e == nil {
		return
	}
	h.m.state, h.m.holder, h.m.expires, h.m.claimed = yardmove.Claimed, hostler, now.Add(lease), now
	if c := e.(yardmove.YardMoveClaimed); c.HostlerRef != hostler || c.ClaimedAt != now.UTC().Format(time.RFC3339) || c.Version != h.m.version || c.MoveID != h.m.id {
		t.Fatalf("YardMoveClaimed %+v, want holder %s at %v v%d", c, hostler, now, h.m.version)
	}
}

// ExpireLease sends an expired CLAIMED hostler move back to REQUESTED; it is drawn just
// before, exactly at and after the lease end.
func (h *mmHarness) ExpireLease(t *rapid.T) {
	h.need(t)
	now := h.now()
	if !h.m.expires.IsZero() {
		now = h.m.expires.Add(rapid.SampledFrom([]time.Duration{-time.Second, 0, time.Second, -time.Hour}).Draw(t, "aroundLease"))
		if now.After(h.clock) {
			h.clock = now
		}
	}
	var want error
	switch {
	case h.m.state != yardmove.Claimed || h.m.driver:
		want = shared.ErrIllegalTransition
		h.cov.hit("expire-illegal")
	case now.Before(h.m.expires):
		want = yardmove.ErrLeaseNotExpired
		h.cov.hit("expire-running")
	default:
		h.cov.hit("expire")
	}
	if got, lease := h.mv.LeaseExpired(now), h.m.state == yardmove.Claimed && !h.m.driver && !now.Before(h.m.expires); got != lease {
		t.Fatalf("LeaseExpired(%v) = %v, model %v (lease ends %v)", now, got, lease, h.m.expires)
	}
	before := h.mv.Snapshot()
	err := h.mv.ExpireLease(now)
	e := h.expect(t, "ExpireLease", err, want, before, "YardMoveLeaseExpired", now)
	if e == nil {
		return
	}
	if x := e.(yardmove.YardMoveLeaseExpired); x.HostlerRef != h.m.holder || x.Version != h.m.version {
		t.Fatalf("YardMoveLeaseExpired %+v, want holder %s v%d", x, h.m.holder, h.m.version)
	}
	h.m.state, h.m.holder, h.m.expires, h.m.claimed = yardmove.Requested, "", time.Time{}, time.Time{}
}

// Complete finishes a CLAIMED move at the destination or, with a note, elsewhere.
func (h *mmHarness) Complete(t *rapid.T) {
	h.need(t)
	caller := rapid.SampledFrom([]string{h.m.holder, h.m.holder, h.m.holder, "h-1", "h-2", ""}).Draw(t, "caller")
	actual := rapid.SampledFrom([]shared.Location{{}, {}, h.m.to, spot2, door1, spot1, {Kind: shared.Spot}, {Kind: "LANE", Code: "x"}}).Draw(t, "actual")
	note := rapid.SampledFrom([]string{"", "  ", "blocked", "blocked", strings.Repeat("n", 200), strings.Repeat("n", 201)}).Draw(t, "note")
	now := h.now()
	target := actual
	if target.IsZero() {
		target = h.m.to
	}
	label, want := h.predictComplete(caller, target, note)
	h.cov.hit(label)
	before := h.mv.Snapshot()
	err := h.mv.Complete(yardmove.CompleteInput{Hostler: caller, Actual: actual, Note: note, At: now})
	e := h.expect(t, "Complete", err, want, before, "YardMoveCompleted", now)
	if e == nil {
		return
	}
	wantEv := yardmove.YardMoveCompleted{
		Header: shared.NewHeader("yardmove", "YardMoveCompleted", h.m.id, now), MoveID: h.m.id, SiteID: h.m.site, TrailerID: "trl-1",
		Performer: h.mv.Performer(), HostlerRef: mmOpt(h.m.holder), FromLocation: h.m.from.Ptr(), ToLocation: h.m.to, ActualLocation: target,
		Reason: h.mv.Reason(), CompletedAt: now.UTC().Format(time.RFC3339), DurationSeconds: int64(now.Sub(h.m.claimed) / time.Second), Version: h.m.version,
	}
	if !reflect.DeepEqual(e, shared.Event(wantEv)) {
		t.Fatalf("YardMoveCompleted %+v, the model predicts %+v", e, wantEv)
	}
	h.m.state, h.m.actual, h.m.expires = yardmove.Completed, target, time.Time{}
}

// predictComplete is the documented order of the completion rules: only a CLAIMED move, only
// by the lease holder of a hostler move, at a valid location, elsewhere only with a note, a
// note of at most 200 characters.
func (h *mmHarness) predictComplete(caller string, target shared.Location, note string) (string, error) {
	switch {
	case h.m.state != yardmove.Claimed:
		return "complete-illegal", shared.ErrIllegalTransition
	case !h.m.driver && caller != h.m.holder:
		return "complete-not-holder", yardmove.ErrNotLeaseHolder
	case (target.Kind != shared.Spot && target.Kind != shared.Door) || shared.IsBlank(target.Code):
		return "complete-invalid", shared.ErrValidation
	case target != h.m.to && shared.IsBlank(note):
		return "complete-unexplained", yardmove.ErrUnexplainedDestination
	case len(note) > 200:
		return "complete-invalid", shared.ErrValidation
	case target != h.m.to:
		return "complete-elsewhere", nil
	}
	return "complete", nil
}

func mmOpt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Cancel withdraws an open hostler move; a visiting driver's move is never cancelled.
func (h *mmHarness) Cancel(t *rapid.T) {
	h.need(t)
	reason := rapid.SampledFrom([]string{"", "gate closed", strings.Repeat("r", 200), strings.Repeat("r", 201), "x\x00"}).Draw(t, "reason")
	now := h.now()
	var want error
	switch {
	case (h.m.state != yardmove.Requested && h.m.state != yardmove.Claimed) || h.m.driver:
		want = shared.ErrIllegalTransition
		h.cov.hit("cancel-illegal")
	case len(reason) > 200 || strings.ContainsRune(reason, 0):
		want = shared.ErrValidation
		h.cov.hit("cancel-invalid")
	default:
		h.cov.hit("cancel")
	}
	before := h.mv.Snapshot()
	err := h.mv.Cancel(reason, now)
	e := h.expect(t, "Cancel", err, want, before, "YardMoveCancelled", now)
	if e == nil {
		return
	}
	wantReason := reason
	if wantReason == "" {
		wantReason = "cancelled"
	}
	if c := e.(yardmove.YardMoveCancelled); c.Reason != wantReason || c.Version != h.m.version {
		t.Fatalf("YardMoveCancelled %+v, want reason %q v%d", c, wantReason, h.m.version)
	}
	h.m.state, h.m.expires = yardmove.Cancelled, time.Time{}
}

// Advance runs the next legal command of the lifecycle (a request when there is no open move,
// a claim, then a completion by the holder, sometimes elsewhere with a note, or an expiry at the
// lease end) with the same postconditions as the drawn actions.
func (h *mmHarness) Advance(t *rapid.T) {
	switch {
	case h.mv == nil || (h.m.state != yardmove.Requested && h.m.state != yardmove.Claimed):
		h.Request(t)
	case h.m.state == yardmove.Requested && !h.m.driver:
		h.Claim(t)
	case h.m.state == yardmove.Claimed && !h.m.driver && rapid.IntRange(0, 3).Draw(t, "letExpire") == 0:
		h.ExpireLease(t)
	default:
		h.Complete(t)
	}
}

// check: the move reads as the model; terminal states stay terminal by construction of
// the model; the persisted form restores to the same move.
func (h *mmHarness) check(t *rapid.T) {
	if h.mv == nil {
		return
	}
	mv, m := h.mv, h.m
	open := m.state == yardmove.Requested || m.state == yardmove.Claimed
	if mv.State() != m.state || mv.HostlerRef() != m.holder || mv.Open() != open || mv.Version() != m.version || mv.Actual() != m.actual ||
		mv.From() != m.from || mv.To() != m.to || mv.ID() != m.id || mv.SiteID() != m.site {
		t.Fatalf("move %s holder %q open %v v%d actual %v, model %+v", mv.State(), mv.HostlerRef(), mv.Open(), mv.Version(), mv.Actual(), m)
	}
	if s := mv.Snapshot(); !s.LeaseExpiresAt.Equal(m.expires) {
		t.Fatalf("lease ends %v, model %v", s.LeaseExpiresAt, m.expires)
	}
	back, err := yardmove.Restore(mv.Snapshot())
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a move the commands produced: %v\n%+v", err, mv.Snapshot())
	}
	if !reflect.DeepEqual(back.Snapshot(), mv.Snapshot()) {
		t.Fatalf("Snapshot/Restore round trip changed the move:\n%+v\n%+v", mv.Snapshot(), back.Snapshot())
	}
}

func runMoveModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		h := &mmHarness{cov: cov, clock: t0}
		cov.repeat(rt, map[string]func(*rapid.T){
			"request": h.Request, "advance": h.Advance, "claim": h.Claim, "expire": h.ExpireLease, "complete": h.Complete, "cancel": h.Cancel,
		}, h.check, h.state)
	})
}

// TestMoveLeaseModelProp: random request / claim / expire / complete / cancel sequences, legal
// and illegal for the current state, agree with the model: each refusal is the documented
// error and changes nothing, each acceptance raises exactly the predicted event; only the lease
// holder completes a hostler move; terminal moves stay terminal; every reachable move survives
// Snapshot/Restore.
func TestMoveLeaseModelProp(t *testing.T) { runMoveModel(t, nil) }

// TestMoveLeaseModelPropCoverage: the generators reach every outcome and every state.
func TestMoveLeaseModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runMoveModel(t, cov)
	cov.require(t, []string{
		"request-refused", "request-driver", "request-hostler", "claim", "claim-illegal", "claim-invalid", "expire", "expire-illegal",
		"expire-running", "complete", "complete-elsewhere", "complete-illegal", "complete-not-holder", "complete-invalid",
		"complete-unexplained", "cancel", "cancel-illegal", "cancel-invalid",
	}, string(yardmove.Requested), string(yardmove.Claimed), string(yardmove.Completed), string(yardmove.Cancelled))
}
