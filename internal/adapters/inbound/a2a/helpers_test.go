package a2a_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	inbounda2a "github.com/claudioed/yard-management/internal/adapters/inbound/a2a"
	"github.com/claudioed/yard-management/internal/adapters/outbound/memory"
	"github.com/claudioed/yard-management/internal/application/outbox"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

// TestMain keeps the expected "unexpected error" log lines out of the output.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

const problemBase = "https://errors.yard-management.warehouse-systems.dev/"

// rig is the A2A adapter over the in-memory store, wired like cmd/a2a: the real
// use cases, the attributing publisher and the idempotency guard, reached
// through the SDK's own JSON-RPC client.
type rig struct {
	t      *testing.T
	env    *yardtest.Env
	client *a2aclient.Client
	keys   int
	seen   []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	store := memory.NewStore(yardtest.T0)
	d := yardtest.Deps(store)
	d.Events = inbounda2a.NewAttributingPublisher(store)
	yard := usecases.New(d)
	deps := inbounda2a.Deps{
		Yard:        yard,
		Clock:       store,
		Idempotency: inbounda2a.IdempotencyDeps{UoW: store, Store: store, Locks: store},
	}
	srv := httptest.NewServer(inbounda2a.Handler(inbounda2a.NewExecutor(deps)))
	t.Cleanup(srv.Close)
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: srv.URL + "/", Version: "test"})
	client, err := a2aclient.NewFromCard(context.Background(), card)
	if err != nil {
		t.Fatalf("NewFromCard: %v", err)
	}
	return &rig{t: t, env: &yardtest.Env{Yard: yard, Store: store, Ctx: context.Background()}, client: client}
}

// seedSite gives WH1 three spots and two doors.
func (r *rig) seedSite() {
	r.env.Site("WH1", []string{"WH1-Y01", "WH1-Y02", "WH1-Y03"}, map[string]string{"WH1-D01": "Inbound", "WH1-D02": "Both"})
}

// parkedTrailer checks a loaded DROP trailer in and completes its gate move,
// so it is PARKED; it returns the trailer id.
func (r *rig) parkedTrailer(plate, unit string) string {
	r.t.Helper()
	in, err := r.env.Yard.CheckInVisit(r.env.Ctx, usecases.CheckInInput{
		SiteID: "WH1", Carrier: "Acme Freight", CarrierSCAC: "ACME", TractorPlate: plate, Purpose: "DROP",
		Trailers: []usecases.TrailerInput{{UnitNumber: unit, Kind: "DRY_VAN", LoadState: "LOADED"}},
	})
	if err != nil {
		r.t.Fatalf("check in %s: %v", plate, err)
	}
	mv := in.Moves[0]
	if _, err := r.env.Yard.CompleteMove(r.env.Ctx, usecases.CompleteMoveInput{MoveID: mv.MoveID, Actual: mv.To}); err != nil {
		r.t.Fatalf("complete the gate move: %v", err)
	}
	return in.Trailers[0].TrailerID
}

// answer is the decoded envelope of one reply.
type answer struct {
	Skill string         `json:"skill"`
	Data  map[string]any `json:"data"`
	Prob  *struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Status int    `json:"status"`
	} `json:"problem"`
	Text string `json:"-"`
}

func (r *rig) send(part *a2a.Part) answer {
	r.t.Helper()
	resp, err := r.client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, part)})
	if err != nil {
		r.t.Fatalf("SendMessage: %v", err)
	}
	msg, ok := resp.(*a2a.Message)
	if !ok || len(msg.Parts) < 2 {
		r.t.Fatalf("reply = %T, want a message with a data and a text part", resp)
	}
	data, ok := msg.Parts[0].Content.(a2a.Data)
	if !ok {
		r.t.Fatalf("first reply part is %T, want data", msg.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var a answer
	if err := json.Unmarshal(raw, &a); err != nil {
		r.t.Fatalf("reply is not the skill envelope: %v (%s)", err, raw)
	}
	text, _ := msg.Parts[1].Content.(a2a.Text)
	a.Text = string(text)
	r.seen = append(r.seen, a.Text)
	if a.Prob != nil {
		r.seen = append(r.seen, a.Prob.Title, a.Prob.Detail)
	}
	return a
}

// skill sends {"skill": id, "arguments": args}.
func (r *rig) skill(id string, args map[string]any) answer {
	r.t.Helper()
	return r.send(a2a.NewDataPart(map[string]any{"skill": id, "arguments": args}))
}

// ok runs a skill and fails the test unless it answered data.
func (r *rig) ok(id string, args map[string]any) answer {
	r.t.Helper()
	a := r.skill(id, args)
	if a.Prob != nil {
		r.t.Fatalf("%s: %d %s: %s", id, a.Prob.Status, a.Prob.Type, a.Prob.Detail)
	}
	return a
}

// write runs a write skill with a fresh idempotency key plus the given arguments.
func (r *rig) write(id string, args map[string]any) answer {
	r.t.Helper()
	r.keys++
	merged := map[string]any{"idempotencyKey": fmt.Sprintf("key-%d", r.keys)}
	for k, v := range args {
		merged[k] = v
	}
	return r.skill(id, merged)
}

func wantProblem(t *testing.T, a answer, status int, slug string) {
	t.Helper()
	if a.Prob == nil {
		t.Fatalf("expected a %d %s problem, got data: %v", status, slug, a.Data)
	}
	if a.Prob.Status != status || a.Prob.Type != problemBase+slug {
		t.Fatalf("problem = %+v, want %d %s", a.Prob, status, slug)
	}
}

// published returns the data of every event named name, as the outbox would
// persist it.
func (r *rig) eventData(name string) []map[string]any {
	r.t.Helper()
	var out []map[string]any
	for _, e := range r.env.Store.Events() {
		if e.EventName() != name {
			continue
		}
		payload, err := outbox.Payload(e)
		if err != nil {
			r.t.Fatalf("payload of %s: %v", name, err)
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(payload, &env); err != nil {
			r.t.Fatalf("decode payload of %s: %v", name, err)
		}
		out = append(out, env.Data)
	}
	return out
}

func door(code string) map[string]any { return map[string]any{"kind": "DOOR", "code": code} }
func spot(code string) map[string]any { return map[string]any{"kind": "SPOT", "code": code} }

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func obj(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}

func list(m map[string]any, key string) []any {
	l, _ := m[key].([]any)
	return l
}
