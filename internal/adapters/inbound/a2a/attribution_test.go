package a2a_test

import (
	"strings"
	"testing"
)

// by is the initiated_by object of an event's data (nil when absent).
func by(t *testing.T, data map[string]any) map[string]any {
	t.Helper()
	v, ok := data["initiated_by"]
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("initiated_by = %v, want an object", v)
	}
	return m
}

// An A2A write stamps initiated_by (via a2a plus the supplied ids) into the
// data of the event it raises, the way the MCP write path does with via mcp.
func TestWriteStampsInitiatedBy(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")

	r.ok(skillMove, map[string]any{
		"idempotencyKey": "k1", "trailerId": id, "to": door("WH1-D02"),
		"proposalId": "prop-9", "approvedBy": "sup-alice", "agentId": "ops-agent-1",
	})
	moves := r.eventData("YardMoveRequested")
	last := moves[len(moves)-1]
	got := by(t, last)
	if got["via"] != "a2a" || got["proposal_id"] != "prop-9" || got["approved_by"] != "sup-alice" || got["agent_id"] != "ops-agent-1" || len(got) != 4 {
		t.Fatalf("initiated_by = %v", got)
	}
	// the original event data is untouched
	if last["trailer_id"] != id || last["reason"] != "TO_DOOR" {
		t.Fatalf("event data lost its fields: %v", last)
	}
}

func TestWriteStampsOnlyWhatTheCallerGave(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	r.ok(skillMove, map[string]any{"idempotencyKey": "k1", "trailerId": id, "to": door("WH1-D02"), "agentId": "  ", "approvedBy": " sup-bob "})
	moves := r.eventData("YardMoveRequested")
	got := by(t, moves[len(moves)-1])
	if got["via"] != "a2a" || got["approved_by"] != "sup-bob" || got["agent_id"] != nil || len(got) != 2 {
		t.Fatalf("initiated_by = %v", got)
	}
}

// REST-path (direct use case) writes carry no initiated_by.
func TestDirectWritesCarryNoInitiatedBy(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	r.parkedTrailer("PLATE1", "T-100")
	for _, name := range []string{"VisitCheckedIn", "TrailerParked", "YardMoveRequested", "YardMoveCompleted"} {
		for _, data := range r.eventData(name) {
			if data["initiated_by"] != nil {
				t.Fatalf("%s from a direct use-case call carries initiated_by: %v", name, data)
			}
		}
	}
}

func TestOverlongAttributionIsRefused(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	setup := len(r.env.Store.Events())
	long := strings.Repeat("x", 129)
	for _, field := range []string{"proposalId", "approvedBy", "agentId"} {
		t.Run(field, func(t *testing.T) {
			a := r.write(skillMove, map[string]any{"trailerId": id, "to": door("WH1-D02"), field: long})
			wantProblem(t, a, 422, "validation")
			if !strings.Contains(a.Prob.Detail, field) {
				t.Fatalf("detail %q does not name %s", a.Prob.Detail, field)
			}
		})
	}
	t.Run("NUL byte", func(t *testing.T) {
		wantProblem(t, r.write(skillMove, map[string]any{"trailerId": id, "to": door("WH1-D02"), "agentId": "a\x00b"}), 422, "validation")
	})
	if got := len(r.env.Store.Events()); got != setup {
		t.Fatalf("%d events after refused calls", got-setup)
	}
}
