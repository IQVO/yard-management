package a2a

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const testAgentURL = "http://yard-management-a2a.warehouse-systems.svc.cluster.local:8093/"

func testCard() *a2a.AgentCard { return Card(Config{AgentURL: testAgentURL, Version: "1.0.0"}) }

// TestCardShape pins the identity, interface and capability surface of the
// Agent Card: the discovery contract other contexts program against.
func TestCardShape(t *testing.T) {
	card := testCard()
	if card.Name != "yard-management" {
		t.Errorf("card name = %q, want yard-management", card.Name)
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("card has %d interfaces, want 1", len(card.SupportedInterfaces))
	}
	iface := card.SupportedInterfaces[0]
	if iface.URL != testAgentURL || iface.ProtocolBinding != a2a.TransportProtocolJSONRPC {
		t.Errorf("interface = %+v, want JSONRPC at the configured agent URL", iface)
	}
	if card.Capabilities.Streaming {
		t.Error("streaming must not be advertised: this is a message-only agent")
	}
	if card.SecuritySchemes != nil || card.SecurityRequirements != nil {
		t.Error("card must declare no security schemes: the surface is unauthenticated fleet-wide")
	}
	if card.Provider == nil || card.Provider.Org != "IQVO" {
		t.Errorf("provider = %+v, want IQVO", card.Provider)
	}
}

// TestCardSkillsAreCuratedAndDeclareAuthority pins the two-skill surface (fleet
// rule: at most two goal-shaped skills) and the authority of each: the read is
// L1, the write is L3 and tagged `write`.
func TestCardSkillsAreCuratedAndDeclareAuthority(t *testing.T) {
	card := testCard()
	want := map[string][]string{
		skillYardStatus:      {"read", "authority:L1"},
		skillRequestYardMove: {"write", "authority:L3"},
	}
	if len(card.Skills) != len(want) {
		t.Fatalf("card has %d skills, want exactly %d", len(card.Skills), len(want))
	}
	for _, s := range card.Skills {
		tags, known := want[s.ID]
		if !known {
			t.Errorf("unexpected skill %q on the card", s.ID)
			continue
		}
		if s.Name == "" || s.Description == "" || len(s.Examples) == 0 {
			t.Errorf("skill %q lacks a name, description or example", s.ID)
		}
		for _, tag := range tags {
			if !slices.Contains(s.Tags, tag) {
				t.Errorf("skill %q must be tagged %q, tags = %v", s.ID, tag, s.Tags)
			}
		}
		levels := 0
		for _, tag := range s.Tags {
			if strings.HasPrefix(tag, "authority:") {
				levels++
			}
		}
		if levels != 1 {
			t.Errorf("skill %q declares %d authority levels, want exactly one", s.ID, levels)
		}
	}
}

// Every advertised example must parse under the SAME strict decoder the
// executor uses, name its own skill, and carry arguments that skill accepts: the
// card never lies about its own contract.
func TestCardExamplesAreTruthful(t *testing.T) {
	for _, s := range testCard().Skills {
		for _, ex := range s.Examples {
			var req skillRequest
			if err := decodeStrict([]byte(ex), &req); err != nil {
				t.Errorf("skill %q example is not valid under the strict decoder: %v", s.ID, err)
				continue
			}
			if req.Skill != s.ID {
				t.Errorf("skill %q example names skill %q", s.ID, req.Skill)
			}
			if err := exampleArgsAccepted(s.ID, req.Arguments); err != nil {
				t.Errorf("skill %q example arguments are refused: %v", s.ID, err)
			}
		}
	}
}

// exampleArgsAccepted runs one example's arguments through the decoder and the
// required-argument rules of its skill.
func exampleArgsAccepted(skill string, raw json.RawMessage) error {
	switch skill {
	case skillYardStatus:
		var args yardStatusArgs
		if err := decodeStrict(raw, &args); err != nil {
			return err
		}
		if _, prob := args.target(); prob != nil {
			return errors.New(prob.Detail)
		}
	case skillRequestYardMove:
		var args requestMoveArgs
		if err := decodeStrict(raw, &args); err != nil {
			return err
		}
		if prob := args.require(); prob != nil {
			return errors.New(prob.Detail)
		}
	}
	return nil
}

// The REST and MCP surfaces name the same things in snake_case or with other
// words; the card must teach only the camelCase vocabulary this surface accepts.
func TestCardOffersOnlyTheCamelCaseVocabulary(t *testing.T) {
	raw, err := json.Marshal(testCard())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"site_id", "trailer_id", "unit_number", "idempotency_key", "proposal_id", "approved_by", "agent_id", "priority_band", "due_by", "request_move", "get_trailer", "list_trailers", "get_yard_board"} {
		if strings.Contains(string(raw), name) {
			t.Errorf("the Agent Card mentions %q, a name this surface does not accept", name)
		}
	}
}

// The write gate: the write skill is a REQUEST for a move (the hostler claims
// it), it needs a human approval upstream and an idempotency key; and the card
// promises nothing of the floor-client actions.
func TestCardDoesNotPromiseWhatTheGateForbids(t *testing.T) {
	card := testCard()
	var write *a2a.AgentSkill
	for i := range card.Skills {
		if card.Skills[i].ID == skillRequestYardMove {
			write = &card.Skills[i]
		}
	}
	if write == nil {
		t.Fatal("no write skill")
	}
	for _, want := range []string{"idempotencyKey", "human", "L3"} {
		if !strings.Contains(write.Description, want) {
			t.Errorf("the write skill description must say %q: %s", want, write.Description)
		}
	}
	if !strings.Contains(card.Description, "floor client") {
		t.Error("the card description must say that gate, hostler and door-work actions stay with the floor client")
	}
}

func TestCardSerializable(t *testing.T) {
	raw, err := json.Marshal(testCard())
	if err != nil {
		t.Fatalf("marshal card: %v", err)
	}
	var back a2a.AgentCard
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("card JSON does not round-trip: %v", err)
	}
	if back.Name != "yard-management" || len(back.Skills) != 2 {
		t.Errorf("round-tripped card = %q with %d skills", back.Name, len(back.Skills))
	}
}

// update regenerates testdata/agent_card.golden.json:
//
//	go test ./internal/adapters/inbound/a2a -run TestAgentCardMatchesTheGolden -update
var update = flag.Bool("update", false, "rewrite the Agent Card golden file")

// TestAgentCardMatchesTheGolden pins the whole card -- skill ids, tags (the
// authority levels), descriptions, argument examples -- so a change to what this
// agent offers is a reviewed diff and never a side effect. The card is also the
// input of the fleet card index of the warehouse-docs site and of the agent
// registry: a change here changes both.
func TestAgentCardMatchesTheGolden(t *testing.T) {
	got, err := json.MarshalIndent(testCard(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "agent_card.golden.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path) //nolint:gosec // a fixed testdata path
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if string(want) != string(got) {
		t.Fatalf("the Agent Card changed; review the diff and regenerate with -update:\n%s", got)
	}
}
