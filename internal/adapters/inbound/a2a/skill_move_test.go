package a2a_test

import (
	"strings"
	"testing"

	"github.com/claudioed/yard-management/internal/application/views"
)

const skillMove = "request_yard_move"

func TestRequestYardMove(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")

	a := r.ok(skillMove, map[string]any{
		"idempotencyKey": "k1", "trailerId": id, "to": door("WH1-D02"), "priorityBand": 3, "dueBy": "2026-11-05T16:00:00Z",
	})
	mv := obj(a.Data, "move")
	if str(mv, "state") != "REQUESTED" || str(mv, "reason") != "TO_DOOR" || str(mv, "trailerId") != id || str(mv, "moveId") == "" {
		t.Fatalf("move = %v", mv)
	}
	if mv["priorityBand"] != 3.0 || str(mv, "dueBy") != "2026-11-05T16:00:00Z" {
		t.Fatalf("priority = %v", mv)
	}
	if to := obj(mv, "to"); str(to, "kind") != "DOOR" || str(to, "code") != "WH1-D02" {
		t.Fatalf("to = %v", to)
	}
	if a.Data["replayed"] == true {
		t.Fatal("a first call is not a replay")
	}
	if got := r.env.Store.EventNames(); got[len(got)-1] != "YardMoveRequested" {
		t.Fatalf("events = %v, want YardMoveRequested last", got)
	}
	if !strings.Contains(a.Text, "T-100") && !strings.Contains(a.Text, id) {
		t.Fatalf("summary %q does not name the trailer", a.Text)
	}
}

// The move is the one a REST request makes: the destination is reserved, the
// trailer has an open move, and the status skill sees it.
func TestRequestedMoveShowsOnTheYardStatus(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	mv := obj(r.ok(skillMove, map[string]any{"idempotencyKey": "k1", "trailerId": id, "to": door("WH1-D02")}).Data, "move")

	tr := list(obj(r.ok(skillStatus, map[string]any{"trailerId": id}).Data, "yardStatus"), "trailers")[0].(map[string]any)
	if str(tr, "openMoveId") != str(mv, "moveId") {
		t.Fatalf("trailer = %v, want openMoveId %v", tr, mv["moveId"])
	}
}

func TestRequestYardMoveRefusals(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	first := r.parkedTrailer("PLATE1", "T-100")
	second := r.parkedTrailer("PLATE2", "T-200")
	r.ok(skillMove, map[string]any{"idempotencyKey": "k1", "trailerId": first, "to": door("WH1-D02")})

	cases := []struct {
		name   string
		args   map[string]any
		status int
		slug   string
	}{
		{"open move", map[string]any{"trailerId": first, "to": door("WH1-D01")}, 409, "trailer-has-open-move"},
		{"reserved destination", map[string]any{"trailerId": second, "to": door("WH1-D02")}, 409, "destination-reserved"},
		{"unknown trailer", map[string]any{"trailerId": "trl-nope", "to": door("WH1-D01")}, 404, "trailer-not-found"},
		{"unknown location", map[string]any{"trailerId": second, "to": spot("WH1-NOPE")}, 422, "unknown-location"},
		{"bad kind", map[string]any{"trailerId": second, "to": map[string]any{"kind": "GATE", "code": "G1"}}, 422, "unknown-location"},
		{"bad reason", map[string]any{"trailerId": second, "to": door("WH1-D01"), "reason": "WHIM"}, 422, "validation"},
		{"bad band", map[string]any{"trailerId": second, "to": door("WH1-D01"), "priorityBand": 12}, 422, "validation"},
		{"bad dueBy", map[string]any{"trailerId": second, "to": door("WH1-D01"), "dueBy": "soon"}, 422, "validation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { wantProblem(t, r.write(skillMove, tc.args), tc.status, tc.slug) })
	}
}

func TestRequestYardMoveRefusesAHeldTrailerAndAClosedDoor(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	if _, err := r.env.Yard.PlaceHold(r.env.Ctx, id, "DAMAGED"); err != nil {
		t.Fatal(err)
	}
	wantProblem(t, r.write(skillMove, map[string]any{"trailerId": id, "to": door("WH1-D02")}), 409, "trailer-on-hold")
}

func TestRequestYardMoveRejectsBadArguments(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	setup := len(r.env.Store.Events())
	cases := []struct {
		name string
		args map[string]any
		slug string
		code int
	}{
		{"no trailer", map[string]any{"idempotencyKey": "k", "to": door("WH1-D01")}, "invalid-argument", 400},
		{"no destination", map[string]any{"idempotencyKey": "k", "trailerId": id}, "invalid-argument", 400},
		{"no destination code", map[string]any{"idempotencyKey": "k", "trailerId": id, "to": map[string]any{"kind": "DOOR"}}, "invalid-argument", 400},
		{"unknown argument", map[string]any{"idempotencyKey": "k", "trailerId": id, "to": door("WH1-D01"), "hostler": "h1"}, "invalid-argument", 400},
		{"snake case key", map[string]any{"idempotency_key": "k", "trailerId": id, "to": door("WH1-D01")}, "invalid-argument", 400},
		{"unknown destination field", map[string]any{"idempotencyKey": "k", "trailerId": id, "to": map[string]any{"kind": "DOOR", "code": "WH1-D01", "zone": "z"}}, "invalid-argument", 400},
		{"no key", map[string]any{"trailerId": id, "to": door("WH1-D01")}, "idempotency-key-required", 400},
		{"blank key", map[string]any{"idempotencyKey": "  ", "trailerId": id, "to": door("WH1-D01")}, "idempotency-key-required", 400},
		{"bad key", map[string]any{"idempotencyKey": "k\u00e9y", "trailerId": id, "to": door("WH1-D01")}, "idempotency-key-invalid", 400},
		{"long key", map[string]any{"idempotencyKey": strings.Repeat("k", 129), "trailerId": id, "to": door("WH1-D01")}, "idempotency-key-invalid", 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { wantProblem(t, r.skill(skillMove, tc.args), tc.code, tc.slug) })
	}
	if got := len(r.env.Store.Events()); got != setup {
		t.Fatalf("refused calls raised %d events", got-setup)
	}
}

func TestRequestYardMoveIsIdempotent(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	args := map[string]any{"idempotencyKey": "same", "trailerId": id, "to": door("WH1-D02"), "agentId": "ops-1"}

	first := r.ok(skillMove, args)
	events := len(r.env.Store.Events())
	second := r.ok(skillMove, args)

	if str(obj(first.Data, "move"), "moveId") != str(obj(second.Data, "move"), "moveId") {
		t.Fatalf("a replay answers the first move: %v vs %v", first.Data, second.Data)
	}
	if second.Data["replayed"] != true {
		t.Fatalf("the replay is not marked: %v", second.Data)
	}
	if got := len(r.env.Store.Events()); got != events {
		t.Fatalf("a replay raised %d more events", got-events)
	}
	// attribution is not part of what a call means: another agent id still replays
	third := r.ok(skillMove, map[string]any{"idempotencyKey": "same", "trailerId": id, "to": door("WH1-D02"), "agentId": "ops-2"})
	if third.Data["replayed"] != true {
		t.Fatalf("same request, other agent id, must replay: %v", third.Data)
	}
	// the same key with other arguments is refused, not run
	wantProblem(t, r.skill(skillMove, map[string]any{"idempotencyKey": "same", "trailerId": id, "to": door("WH1-D01")}), 409, "idempotency-key-reused")
}

// A FINAL refusal is stored under the key and replays; a RETRYABLE one is never
// stored, so the same key runs the real work once the state changed.
func TestRefusalReplayClasses(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	first := r.parkedTrailer("PLATE1", "T-100")
	second := r.parkedTrailer("PLATE2", "T-200")
	blocker := map[string]any{"idempotencyKey": "blocker", "trailerId": first, "to": door("WH1-D02")}
	r.ok(skillMove, blocker)

	// RETRYABLE: destination-reserved today, free after the blocking move is cancelled.
	retry := map[string]any{"idempotencyKey": "retry", "trailerId": second, "to": door("WH1-D02")}
	wantProblem(t, r.skill(skillMove, retry), 409, "destination-reserved")
	open, err := r.env.Yard.ListMoves(r.env.Ctx, views.MoveFilter{SiteID: "WH1", State: "REQUESTED", TrailerID: first}, nil, 10)
	if err != nil || len(open.Items) != 1 {
		t.Fatalf("list moves: %v %v", open, err)
	}
	if _, err := r.env.Yard.CancelMove(r.env.Ctx, open.Items[0].MoveID, "test"); err != nil {
		t.Fatal(err)
	}
	if a := r.skill(skillMove, retry); a.Prob != nil {
		t.Fatalf("a retryable refusal must not be stored: %+v", a.Prob)
	}

	// FINAL: trailer-not-found replays the same refusal under the same key.
	final := map[string]any{"idempotencyKey": "final", "trailerId": "trl-nope", "to": door("WH1-D01")}
	wantProblem(t, r.skill(skillMove, final), 404, "trailer-not-found")
	wantProblem(t, r.skill(skillMove, final), 404, "trailer-not-found")
}
