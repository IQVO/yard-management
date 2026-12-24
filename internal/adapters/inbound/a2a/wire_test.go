package a2a_test

import (
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

func TestUnknownSkillIsAnsweredInBand(t *testing.T) {
	r := newRig(t)
	wantProblem(t, r.skill("launch_rocket", map[string]any{}), 400, "unknown-skill")
	// the REST/MCP tool names are not skills of this agent
	for _, tool := range []string{"request_move", "get_trailer", "list_trailers", "get_yard_board", "cancel_move", "place_hold"} {
		wantProblem(t, r.skill(tool, map[string]any{}), 400, "unknown-skill")
	}
}

func TestASkillRequestMayArriveAsText(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	a := r.send(a2a.NewTextPart(`{"skill":"yard_status","arguments":{"siteId":"WH1"}}`))
	if a.Prob != nil || a.Skill != "yard_status" {
		t.Fatalf("answer = %+v", a)
	}
}

func TestAMalformedRequestIsAnsweredInBand(t *testing.T) {
	r := newRig(t)
	wantProblem(t, r.send(a2a.NewTextPart("where is my trailer?")), 400, "malformed-skill-request")
	wantProblem(t, r.send(a2a.NewDataPart(map[string]any{"arguments": map[string]any{}})), 400, "malformed-skill-request")
}

// Nothing in an answer teaches an agent a REST or MCP name it would then be
// refused as an unknown argument.
func TestAnswersTeachOnlyTheA2AVocabulary(t *testing.T) {
	r := newRig(t)
	r.seedSite()
	id := r.parkedTrailer("PLATE1", "T-100")
	r.skill(skillStatus, map[string]any{})
	r.skill(skillStatus, map[string]any{"trailerId": "trl-nope"})
	r.write(skillMove, map[string]any{"trailerId": id, "to": door("WH1-D02")})
	r.write(skillMove, map[string]any{"trailerId": id, "to": door("WH1-D01")}) // trailer-has-open-move
	r.skill(skillMove, map[string]any{"trailerId": id, "to": door("WH1-D01")})
	for _, text := range r.seen {
		for _, banned := range []string{"request_move", "get_trailer", "list_trailers", "get_yard_board", "idempotency_key"} {
			if strings.Contains(strings.ToLower(text), banned) {
				t.Fatalf("an answer mentions %q: %s", banned, text)
			}
		}
	}
}
