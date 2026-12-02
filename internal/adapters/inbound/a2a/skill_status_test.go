package a2a_test

import (
	"strings"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

const skillStatus = "yard_status"

func TestYardStatusWhereIsATrailerById(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")

	a := r.ok(skillStatus, map[string]any{"trailerId": id})
	ys := obj(a.Data, "yardStatus")
	if str(ys, "scope") != "trailer" {
		t.Fatalf("scope = %v", ys["scope"])
	}
	trailers := list(ys, "trailers")
	if len(trailers) != 1 {
		t.Fatalf("trailers = %v", trailers)
	}
	tr := trailers[0].(map[string]any)
	if str(tr, "trailerId") != id || str(tr, "unitNumber") != "T-100" || str(tr, "state") != "PARKED" || str(tr, "siteId") != "WH1" {
		t.Fatalf("trailer = %v", tr)
	}
	loc := obj(tr, "location")
	if str(loc, "kind") != "SPOT" || str(loc, "code") == "" {
		t.Fatalf("location = %v", loc)
	}
	if !strings.Contains(a.Text, "T-100") {
		t.Fatalf("summary %q does not name the trailer", a.Text)
	}
}

func TestYardStatusDwellMinutesCountFromArrival(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	r.env.Store.Advance(95 * time.Minute)

	tr := list(obj(r.ok(skillStatus, map[string]any{"trailerId": id}).Data, "yardStatus"), "trailers")[0].(map[string]any)
	if tr["dwellMinutes"] != 95.0 {
		t.Fatalf("dwellMinutes = %v, want 95", tr["dwellMinutes"])
	}
}

func TestYardStatusByUnitNumber(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	r.parkedTrailer("PLATE2", "T-200")

	a := r.ok(skillStatus, map[string]any{"unitNumber": "T-100"})
	trailers := list(obj(a.Data, "yardStatus"), "trailers")
	if len(trailers) != 1 || str(trailers[0].(map[string]any), "trailerId") != id {
		t.Fatalf("trailers = %v", trailers)
	}
	// a site narrows the lookup
	a = r.ok(skillStatus, map[string]any{"unitNumber": "T-100", "siteId": "WH1"})
	if len(list(obj(a.Data, "yardStatus"), "trailers")) != 1 {
		t.Fatalf("with siteId: %v", a.Data)
	}
	wantProblem(t, r.skill(skillStatus, map[string]any{"unitNumber": "T-100", "siteId": "WH9"}), 404, "trailer-not-found")
	wantProblem(t, r.skill(skillStatus, map[string]any{"unitNumber": "NOPE"}), 404, "trailer-not-found")
}

func TestYardStatusUnknownTrailerId(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	wantProblem(t, r.skill(skillStatus, map[string]any{"trailerId": "trl-nope"}), 404, "trailer-not-found")
}

func TestYardStatusOfASiteCountsWhatIsOnSite(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	a := r.parkedTrailer("PLATE1", "T-100")
	r.parkedTrailer("PLATE2", "T-200")
	r.parkedTrailer("PLATE3", "T-300")
	if _, err := r.env.Yard.RequestMove(r.env.Ctx, usecases.RequestMoveInput{TrailerID: a, To: shared.Location{Kind: shared.Door, Code: "WH1-D02"}}); err != nil {
		t.Fatal(err)
	}

	ys := obj(r.ok(skillStatus, map[string]any{"siteId": "WH1"}).Data, "yardStatus")
	if str(ys, "scope") != "site" {
		t.Fatalf("scope = %v", ys["scope"])
	}
	site := obj(ys, "site")
	if site["trailersOnSite"] != 3.0 || site["openMoves"] != 1.0 || site["inMove"] != 0.0 {
		t.Fatalf("site = %v", site)
	}
	if spots := obj(site, "spots"); spots["total"] != 3.0 || spots["occupied"] != 3.0 {
		t.Fatalf("spots = %v", spots)
	}
	if doors := obj(site, "doors"); doors["total"] != 2.0 || doors["occupied"] != 0.0 {
		t.Fatalf("doors = %v", doors)
	}
	trailers := list(ys, "trailers")
	if len(trailers) != 3 {
		t.Fatalf("trailers = %v", trailers)
	}
	if first := trailers[0].(map[string]any); str(first, "unitNumber") != "T-100" {
		t.Fatalf("trailers are not ordered by arrival: %v", trailers)
	}
	if ex := list(ys, "exceptions"); ex == nil || len(ex) != 0 {
		t.Fatalf("a calm yard has no exceptions, got %v", ys["exceptions"])
	}
}

func TestYardStatusOfAnEmptySiteListsNoTrailers(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	ys := obj(r.ok(skillStatus, map[string]any{"siteId": "WH1"}).Data, "yardStatus")
	if tr := list(ys, "trailers"); tr == nil || len(tr) != 0 {
		t.Fatalf("trailers = %v, want []", ys["trailers"])
	}
}

func TestYardStatusUnknownSite(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	wantProblem(t, r.skill(skillStatus, map[string]any{"siteId": "NOPE"}), 404, "site-not-found")
}

// The ranking is code, not the model: holds first (most dangerous reason
// first), then overdue moves (longest overdue first), then expired leases.
func TestYardStatusRanksExceptionsDeterministically(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	r.env.Site("WH1", []string{"WH1-Y04"}, nil) // a fourth spot
	ids := map[string]string{}
	for plate, unit := range map[string]string{"P1": "T-1", "P2": "T-2", "P3": "T-3", "P4": "T-4"} {
		ids[unit] = r.parkedTrailer(plate, unit)
	}
	hold := func(unit string, reason trailer.HoldReason) {
		if _, err := r.env.Yard.PlaceHold(r.env.Ctx, ids[unit], reason); err != nil {
			t.Fatal(err)
		}
	}
	hold("T-1", "DAMAGED")
	hold("T-2", "SECURITY")
	// T-3 gets a move due two hours before the clock; T-4 none.
	if _, err := r.env.Yard.RequestMove(r.env.Ctx, usecases.RequestMoveInput{
		TrailerID: ids["T-3"], To: shared.Location{Kind: shared.Door, Code: "WH1-D02"}, DueBy: yardtest.T0.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	a := r.ok(skillStatus, map[string]any{"siteId": "WH1"})
	ex := list(obj(a.Data, "yardStatus"), "exceptions")
	if len(ex) != 3 {
		t.Fatalf("exceptions = %v, want 3", ex)
	}
	want := []struct{ kind, unit, reason string }{
		{"trailer_on_hold", "T-2", "SECURITY"},
		{"trailer_on_hold", "T-1", "DAMAGED"},
		{"move_overdue", "T-3", ""},
	}
	for i, w := range want {
		e := ex[i].(map[string]any)
		if e["rank"] != float64(i+1) || str(e, "kind") != w.kind || str(e, "unitNumber") != w.unit || str(e, "reason") != w.reason {
			t.Fatalf("exception %d = %v, want %+v", i+1, e, w)
		}
	}
	if overdue := ex[2].(map[string]any); overdue["minutes"] != 120.0 || str(overdue, "moveId") == "" {
		t.Fatalf("overdue = %v, want 120 minutes and a move id", overdue)
	}
	if !strings.Contains(a.Text, "3 exceptions") {
		t.Fatalf("summary %q", a.Text)
	}
}

func TestYardStatusFlagsAnExpiredLease(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("P1", "T-1")
	if _, err := r.env.Yard.RequestMove(r.env.Ctx, usecases.RequestMoveInput{TrailerID: id, To: shared.Location{Kind: shared.Door, Code: "WH1-D02"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.env.Yard.ClaimNextMove(r.env.Ctx, "WH1", "hostler-1"); err != nil {
		t.Fatal(err)
	}
	r.env.Store.Advance(time.Hour) // far past any lease

	ys := obj(r.ok(skillStatus, map[string]any{"siteId": "WH1"}).Data, "yardStatus")
	ex := list(ys, "exceptions")
	if len(ex) != 1 || str(ex[0].(map[string]any), "kind") != "lease_expired" {
		t.Fatalf("exceptions = %v, want one lease_expired", ex)
	}
	if site := obj(ys, "site"); site["inMove"] != 1.0 {
		t.Fatalf("site = %v", site)
	}
}

func TestYardStatusOfAHeldTrailerReportsTheHold(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("P1", "T-1")
	if _, err := r.env.Yard.PlaceHold(r.env.Ctx, id, "QUALITY"); err != nil {
		t.Fatal(err)
	}
	ys := obj(r.ok(skillStatus, map[string]any{"trailerId": id}).Data, "yardStatus")
	ex := list(ys, "exceptions")
	if len(ex) != 1 || str(ex[0].(map[string]any), "reason") != "QUALITY" {
		t.Fatalf("exceptions = %v", ex)
	}
}

func TestYardStatusRejectsBadArguments(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	cases := []struct {
		name string
		args map[string]any
	}{
		{"nothing to look up", map[string]any{}},
		{"blank site", map[string]any{"siteId": "  "}},
		{"id and unit together", map[string]any{"trailerId": "a", "unitNumber": "b"}},
		{"id and site together", map[string]any{"trailerId": "a", "siteId": "WH1"}},
		{"unknown argument", map[string]any{"siteId": "WH1", "limit": 5}},
		{"snake case", map[string]any{"site_id": "WH1"}},
		{"wrong type", map[string]any{"siteId": 7}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { wantProblem(t, r.skill(skillStatus, tc.args), 400, "invalid-argument") })
	}
}

// The read skill changes nothing: no events, no idempotency record.
func TestYardStatusIsReadOnly(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("P1", "T-1")
	before := len(r.env.Store.Events())
	r.ok(skillStatus, map[string]any{"siteId": "WH1"})
	r.ok(skillStatus, map[string]any{"trailerId": id})
	r.ok(skillStatus, map[string]any{"unitNumber": "T-1"})
	if got := len(r.env.Store.Events()); got != before {
		t.Fatalf("read skill raised %d events", got-before)
	}
}
