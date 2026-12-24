package mcp_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/yardpolicy"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

func list(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	l, ok := m[key].([]any)
	if !ok {
		t.Fatalf("%s is not a list in %v", key, m)
	}
	return l
}

func obj(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%v is not an object", v)
	}
	return m
}

func (r *rig) declareFreeTime(minutes int) {
	r.t.Helper()
	_, err := r.env.Yard.DeclareYardPolicy(r.env.Ctx, usecases.DeclarePolicyInput{SiteID: "WH1", Policy: yardpolicy.DeclareInput{LeaseSeconds: 300, SealMismatchAction: yardpolicy.Flag, FreeTimeMinutes: minutes}})
	if err != nil {
		r.t.Fatalf("declare policy: %v", err)
	}
}

func TestRecommendNextDoor(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	r.declareFreeTime(120)
	first := r.parkedTrailer("PLATE1", "T-100")
	r.env.Store.Advance(30 * time.Minute)
	second := r.parkedTrailer("PLATE2", "T-200")
	r.env.Store.Advance(30 * time.Minute)
	events := len(r.published(0))

	got := r.ok("recommend_next_door", map[string]any{"siteId": "WH1"}).Data
	ranked := list(t, got, "ranked")
	if len(ranked) != 2 {
		t.Fatalf("ranked = %v", ranked)
	}
	top := obj(t, ranked[0])
	if top["trailerId"] != first || top["rank"] != float64(1) || top["remainingMinutes"] != float64(60) || top["reasonCode"] != "FREE_TIME_RUNNING" || top["basis"] != "FREE_TIME" {
		t.Fatalf("top = %v", top)
	}
	if obj(t, ranked[1])["trailerId"] != second {
		t.Fatalf("second = %v", ranked[1])
	}
	if doors := list(t, got, "freeDoors"); len(doors) != 2 {
		t.Fatalf("freeDoors = %v", doors)
	}
	if list(t, got, "excluded") == nil || obj(t, got["policy"])["freeTimeMinutes"] != float64(120) {
		t.Fatalf("answer = %v", got)
	}
	if after := len(r.published(0)); after != events {
		t.Fatalf("a recommendation published %d events", after-events)
	}
	wantError(t, r.call("recommend_next_door", map[string]any{"siteId": "NOPE"}), "site-not-found")
}

func TestProposePickupPlan(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	pickup := yardtest.T0.Add(3 * time.Hour).Format(time.RFC3339)
	events := len(r.published(0))

	got := r.ok("propose_pickup_plan", map[string]any{"trailerId": id, "pickupAt": pickup}).Data
	steps := list(t, got, "steps")
	if len(steps) != 2 || got["escalate"] != false {
		t.Fatalf("plan = %v", got)
	}
	move := obj(t, steps[1])
	if move["kind"] != "MOVE_TO_DOOR" || move["tool"] != "request_move" || move["authority"] != "L3" {
		t.Fatalf("move step = %v", move)
	}
	if args := obj(t, move["arguments"]); args["trailerId"] != id || obj(t, args["to"])["code"] != "WH1-D01" {
		t.Fatalf("move arguments = %v", args)
	}
	if after := len(r.published(0)); after != events {
		t.Fatalf("a plan published %d events: it is read-only", after-events)
	}
	// The plan changed nothing: the trailer has no move.
	if tr := r.ok("get_trailer", map[string]any{"trailerId": id}).Data; tr["openMoveId"] != nil {
		t.Fatalf("trailer = %v", tr)
	}

	escalated := r.ok("propose_pickup_plan", map[string]any{"appointmentId": "appt-nope", "pickupAt": pickup}).Data
	if escalated["escalate"] != true || !slices.Equal(list(t, escalated, "escalationReasons"), []any{"UNKNOWN_APPOINTMENT"}) {
		t.Fatalf("escalated = %v", escalated)
	}
}

func TestProposePickupPlanRefusals(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	pickup := yardtest.T0.Add(time.Hour).Format(time.RFC3339)
	wantError(t, r.call("propose_pickup_plan", map[string]any{"pickupAt": pickup}), "validation")
	wantError(t, r.call("propose_pickup_plan", map[string]any{"trailerId": id, "appointmentId": "appt-1", "pickupAt": pickup}), "validation")
	wantError(t, r.call("propose_pickup_plan", map[string]any{"trailerId": id, "pickupAt": "tomorrow"}), "validation")
	wantError(t, r.call("propose_pickup_plan", map[string]any{"trailerId": id, "pickupAt": yardtest.T0.Add(-time.Hour).Format(time.RFC3339)}), "validation")
	wantError(t, r.call("propose_pickup_plan", map[string]any{"trailerId": "trl-nope", "pickupAt": pickup}), "trailer-not-found")
}

func TestListGateRecordGaps(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	r.declareFreeTime(60)
	r.parkedTrailer("PLATE1", "T-100")
	r.env.Store.Advance(90 * time.Minute)
	events := len(r.published(0))

	got := r.ok("list_gate_record_gaps", map[string]any{"siteId": "WH1"}).Data
	gaps := list(t, got, "missingCheckOuts")
	if len(gaps) != 1 {
		t.Fatalf("answer = %v", got)
	}
	g := obj(t, gaps[0])
	if g["code"] != "CHECKOUT_MISSING_PAST_POLICY_TIME" || g["minutesOnSite"] != float64(90) || g["limitMinutes"] != float64(60) || g["overMinutes"] != float64(30) || g["limitSource"] != "FREE_TIME" {
		t.Fatalf("gap = %v", g)
	}
	if len(list(t, got, "unseenTrailers")) != 0 || len(list(t, got, "unjudgedVisitIds")) != 0 {
		t.Fatalf("answer = %v", got)
	}
	if after := len(r.published(0)); after != events {
		t.Fatalf("the read published %d events", after-events)
	}
	wantError(t, r.call("list_gate_record_gaps", map[string]any{"siteId": "NOPE"}), "site-not-found")
}

func TestCheckTimeOnSite(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	r.parkedTrailer("PLATE1", "T-100")
	visits := items(t, r.ok("list_visits", map[string]any{"siteId": "WH1"}))
	visitID := str(obj(t, visits[0]), "visitId")
	r.env.Store.Advance(75 * time.Minute)

	got := r.ok("check_time_on_site", map[string]any{"visitId": visitID}).Data
	if got["status"] != "ON_SITE" || got["recordedMinutes"] != float64(75) || got["gateOut"] != nil || got["claimedMinutes"] != nil || got["verdict"] != nil {
		t.Fatalf("no claim: %v", got)
	}
	got = r.ok("check_time_on_site", map[string]any{"visitId": visitID, "claimedMinutes": 100}).Data
	if got["claimedMinutes"] != float64(100) || got["differenceMinutes"] != float64(25) || got["verdict"] != "EXCEEDS_RECORD" {
		t.Fatalf("claim: %v", got)
	}
	got = r.ok("check_time_on_site", map[string]any{"visitId": visitID, "claimedMinutes": 0}).Data
	if got["differenceMinutes"] != float64(-75) || got["verdict"] != "BELOW_RECORD" {
		t.Fatalf("a claim of zero is a claim: %v", got)
	}
	// The answer holds minutes and instants, never an amount.
	for k := range got {
		if strings.Contains(strings.ToLower(k), "amount") || strings.Contains(strings.ToLower(k), "cost") || strings.Contains(strings.ToLower(k), "fee") {
			t.Errorf("answer field %q looks like money", k)
		}
	}
	wantError(t, r.call("check_time_on_site", map[string]any{"visitId": "visit-nope"}), "visit-not-found")
	wantError(t, r.call("check_time_on_site", map[string]any{"visitId": visitID, "claimedMinutes": -1}), "validation")
}
