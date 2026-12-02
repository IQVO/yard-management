//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	// Real Postgres comes from the shared testcontainers helpers.
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/claudioed/yard-management/internal/adapters/outbound/postgres"
	"github.com/claudioed/yard-management/internal/adapters/outbound/system"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/testing/pgtest"
)

func TestMain(m *testing.M) {
	m.Run()
	pgtest.Shutdown()
}

// boot runs the real entry point on a fresh database and a free port, waits
// until /readyz is 200 and returns the agent's base URL and the database URL.
// No Kafka is started or configured: this binary dials none.
func boot(t *testing.T) (base, dsn string) {
	t.Helper()
	dsn = pgtest.EmptyURL(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	base = "http://" + addr + "/"
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("A2A_ADDR", addr)
	t.Setenv("A2A_AGENT_URL", base)
	t.Setenv("SHUTDOWN_DRAIN_DELAY", "0s")
	t.Setenv("LOG_LEVEL", "error")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
		}
	})
	deadline := time.Now().Add(90 * time.Second)
	for {
		if resp, err := http.Get(base + "readyz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base, dsn
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the A2A agent never became ready")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// fixture seeds the local copies the way the consumers will (one site, three
// spots, two doors) and drives one DROP visit through the SAME use cases the REST
// API runs, so a trailer is PARKED when the A2A calls start.
func fixture(t *testing.T, dsn string) string {
	t.Helper()
	ctx := context.Background()
	pool := pgtest.Open(t, dsn)
	feed := postgres.NewLocations(pool)
	for _, step := range []error{
		feed.ApplyZone(ctx, "WH1-yard", "WH1"), feed.ApplyZone(ctx, "WH1-dock", "WH1"),
		feed.ApplySlot(ctx, "WH1-Y01", "WH1-yard", shared.Spot, "", ""), feed.ApplySlot(ctx, "WH1-Y02", "WH1-yard", shared.Spot, "", ""),
		feed.ApplySlot(ctx, "WH1-D01", "WH1-dock", shared.Door, "Inbound", ""), feed.ApplySlot(ctx, "WH1-D02", "WH1-dock", shared.Door, "Both", ""),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	yard := usecases.New(yardDeps(pool, postgres.NewUnitOfWork(pool), postgres.NewLocks(), system.NewClock(), postgres.NewOutbox(pool)))
	in, err := yard.CheckInVisit(ctx, usecases.CheckInInput{
		SiteID: "WH1", Carrier: "Acme Freight", CarrierSCAC: "ACME", TractorPlate: "ABC1D23", Purpose: "DROP",
		Trailers: []usecases.TrailerInput{{UnitNumber: "TR-1", Kind: "DRY_VAN", LoadState: "LOADED"}},
	})
	if err != nil {
		t.Fatalf("check in: %v", err)
	}
	if _, err := yard.CompleteMove(ctx, usecases.CompleteMoveInput{MoveID: in.Moves[0].MoveID}); err != nil {
		t.Fatalf("complete the arrival move: %v", err)
	}
	return in.Trailers[0].TrailerID
}

func call(t *testing.T, c *a2aclient.Client, skill string, args map[string]any) map[string]any {
	t.Helper()
	return skillCall(t, c, skill, args)
}

// The real entry point on real Postgres, driven only through a real A2A client
// over HTTP: the Agent Card, a read over rows the use cases wrote, an attributed
// write whose event is in the REAL outbox with initiated_by, an idempotent
// replay that adds no row, and the same refusals the REST adapter gives.
func TestA2AOnRealPostgres(t *testing.T) {
	base, dsn := boot(t)
	trailerID := fixture(t, dsn)
	pool := pgtest.Open(t, dsn)

	card, err := http.Get(base + ".well-known/agent-card.json")
	if err != nil || card.StatusCode != http.StatusOK {
		t.Fatalf("agent card: %v %v", card, err)
	}
	_ = card.Body.Close()

	client, err := a2aclient.NewFromCard(context.Background(), &a2a.AgentCard{
		Name: "itest", SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(base, a2a.TransportProtocolJSONRPC)},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a read answers from the rows the REST use cases wrote", func(t *testing.T) {
		got := call(t, client, "yard_status", map[string]any{"siteId": "WH1"})
		raw, _ := json.Marshal(got)
		if got["problem"] != nil || !strings.Contains(string(raw), trailerID) || !strings.Contains(string(raw), `"trailersOnSite":1`) {
			t.Fatalf("yard_status = %s", raw)
		}
		if p, _ := call(t, client, "yard_status", map[string]any{"siteId": "NOPE"})["problem"].(map[string]any); p == nil || p["status"] != 404.0 {
			t.Fatalf("an unknown site is a 404 problem, got %v", p)
		}
	})

	args := map[string]any{
		"idempotencyKey": "a2a-itest-1", "trailerId": trailerID, "to": map[string]any{"kind": "DOOR", "code": "WH1-D02"},
		"proposalId": "prop-1", "approvedBy": "sup-alice", "agentId": "ops-agent-1",
	}
	before := pgtest.Count(t, pool, "outbox")

	t.Run("a write raises its event in the real outbox attributed to a2a", func(t *testing.T) {
		got := call(t, client, "request_yard_move", args)
		if got["problem"] != nil {
			t.Fatalf("request_yard_move = %v", got)
		}
		if after := pgtest.Count(t, pool, "outbox"); after != before+1 {
			t.Fatalf("outbox rows %d -> %d, want exactly one new row", before, after)
		}
		var payload string
		pgtest.Scan(t, pool, `SELECT payload::text FROM outbox WHERE payload->>'type' = 'YardMoveRequested' ORDER BY id DESC LIMIT 1`, nil, &payload)
		var env struct {
			Data struct {
				InitiatedBy map[string]string `json:"initiated_by"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			t.Fatal(err)
		}
		by := env.Data.InitiatedBy
		if by["via"] != "a2a" || by["proposal_id"] != "prop-1" || by["approved_by"] != "sup-alice" || by["agent_id"] != "ops-agent-1" {
			t.Fatalf("initiated_by = %v, payload %s", by, payload)
		}
	})

	t.Run("the same key and arguments replay and add no row", func(t *testing.T) {
		rows := pgtest.Count(t, pool, "outbox")
		got := call(t, client, "request_yard_move", args)
		data, _ := got["data"].(map[string]any)
		if got["problem"] != nil || data["replayed"] != true {
			t.Fatalf("replay = %v", got)
		}
		if after := pgtest.Count(t, pool, "outbox"); after != rows {
			t.Fatalf("a replay added %d outbox rows", after-rows)
		}
	})

	t.Run("a refusal carries the REST slug and status", func(t *testing.T) {
		got := call(t, client, "request_yard_move", map[string]any{
			"idempotencyKey": "a2a-itest-2", "trailerId": trailerID, "to": map[string]any{"kind": "DOOR", "code": "WH1-D01"},
		})
		p, _ := got["problem"].(map[string]any)
		if p == nil || p["status"] != 409.0 || !strings.HasSuffix(p["type"].(string), "/trailer-has-open-move") {
			t.Fatalf("second move of the same trailer = %v", got)
		}
	})
}
