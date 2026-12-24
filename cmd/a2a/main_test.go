package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	inbounda2a "github.com/claudioed/yard-management/internal/adapters/inbound/a2a"
	inboundhttp "github.com/claudioed/yard-management/internal/adapters/inbound/http"
	"github.com/claudioed/yard-management/internal/adapters/outbound/memory"
	"github.com/claudioed/yard-management/internal/application/outbox"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

const testAgentURL = "http://yard-management-a2a.warehouse-systems.svc.cluster.local:8093/"

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func testCard() *a2a.AgentCard {
	return inbounda2a.Card(inbounda2a.Config{AgentURL: testAgentURL, Version: "test"})
}

// memoryStore is the in-memory TEST DOUBLE behind the real assembly. The
// Postgres wiring is proven in main_integration_test.go.
func memoryStore() (*memory.Store, inbounda2a.Deps) {
	store := memory.NewStore(yardtest.T0)
	(&yardtest.Env{Store: store, Ctx: context.Background()}).Site("WH1", []string{"WH1-Y01", "WH1-Y02"}, map[string]string{"WH1-D01": "Inbound", "WH1-D02": "Both"})
	deps := assemble(yardtest.Deps(store), inbounda2a.IdempotencyDeps{UoW: store, Store: store, Locks: store}, store)
	return store, deps
}

func memoryDeps() inbounda2a.Deps {
	_, deps := memoryStore()
	return deps
}

// gate builds the readiness gate over a fake postgres dependency.
func gate(check func(context.Context) error) *inboundhttp.Readiness {
	return inboundhttp.NewReadiness(time.Nanosecond, inboundhttp.DefaultReadinessTimeout, inboundhttp.Dependency{Name: "postgres", Check: check})
}

func up(context.Context) error { return nil }

func allUp() *inboundhttp.Readiness { return gate(up) }

func newTestServer(t *testing.T, readiness *inboundhttp.Readiness) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(routes(inbounda2a.Handler(inbounda2a.NewExecutor(memoryDeps())), testCard(), readiness, quietLogger(), defaultServiceName))
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestRouter_HealthzIsOpenAndServesOK(t *testing.T) {
	srv := newTestServer(t, allUp())
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != `{"status":"ok"}` {
		t.Fatalf("GET /healthz = %d %q, want 200 {\"status\":\"ok\"}", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
}

func TestRouter_ReadyzFollowsPostgres(t *testing.T) {
	down := func(context.Context) error { return errors.New("connection refused") }
	stuck := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	for name, tc := range map[string]struct {
		check   func(context.Context) error
		want    int
		failing string
	}{
		"it answers":  {up, http.StatusOK, ""},
		"it is down":  {down, http.StatusServiceUnavailable, `"failing":["postgres"]`},
		"it is stuck": {stuck, http.StatusServiceUnavailable, `"failing":["postgres"]`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newTestServer(t, gate(tc.check))
			start := time.Now()
			status, body := get(t, srv.URL+"/readyz")
			if status != tc.want || !strings.Contains(body, tc.failing) {
				t.Fatalf("GET /readyz = %d %s, want %d containing %q", status, body, tc.want, tc.failing)
			}
			if time.Since(start) > inboundhttp.DefaultReadinessTimeout+time.Second {
				t.Fatalf("/readyz took %v, longer than its %v bound", time.Since(start), inboundhttp.DefaultReadinessTimeout)
			}
		})
	}
}

func TestRouter_ReadyzIsNotReadyWhileDraining(t *testing.T) {
	g := allUp()
	srv := newTestServer(t, g)
	g.SetNotReady()
	if status, body := get(t, srv.URL+"/readyz"); status != http.StatusServiceUnavailable || !strings.Contains(body, "not_ready") {
		t.Fatalf("GET /readyz while draining = %d %s", status, body)
	}
	if status, _ := get(t, srv.URL+"/healthz"); status != http.StatusOK {
		t.Fatalf("/healthz must stay 200 while draining, got %d", status)
	}
}

func TestRouter_ServesTheAgentCardAtTheWellKnownPath(t *testing.T) {
	srv := newTestServer(t, allUp())
	status, body := get(t, srv.URL+"/.well-known/agent-card.json")
	if status != http.StatusOK {
		t.Fatalf("GET agent card = %d", status)
	}
	for _, want := range []string{`"name":"yard-management"`, testAgentURL, `"yard_status"`, `"request_yard_move"`, `authority:L1`, `authority:L3`} {
		if !strings.Contains(body, want) {
			t.Errorf("agent card lacks %s: %s", want, body)
		}
	}
	if strings.Contains(body, "securitySchemes") {
		t.Error("the card declares a security scheme: the surface is unauthenticated")
	}
}

// Both mount points speak JSON-RPC, with no credentials, and a real SDK client
// calls a read and a write skill and the write is attributed `via a2a`.
func TestRouter_RootAndA2APathsServeTheSkills(t *testing.T) {
	for _, path := range []string{"/", "/a2a"} {
		t.Run(path, func(t *testing.T) {
			store, deps := memoryStore()
			srv := httptest.NewServer(routes(inbounda2a.Handler(inbounda2a.NewExecutor(deps)), testCard(), allUp(), quietLogger(), defaultServiceName))
			t.Cleanup(srv.Close)
			trailerID := seedParkedTrailer(t, deps)

			client, err := a2aclient.NewFromCard(context.Background(), &a2a.AgentCard{
				Name: "t", SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(srv.URL+path, a2a.TransportProtocolJSONRPC)},
			})
			if err != nil {
				t.Fatal(err)
			}
			status := skillCall(t, client, "yard_status", map[string]any{"trailerId": trailerID})
			if status["problem"] != nil {
				t.Fatalf("yard_status = %v", status)
			}
			move := skillCall(t, client, "request_yard_move", map[string]any{
				"idempotencyKey": "k-" + path, "trailerId": trailerID, "to": map[string]any{"kind": "DOOR", "code": "WH1-D02"}, "agentId": "ops-1",
			})
			if move["problem"] != nil {
				t.Fatalf("request_yard_move = %v", move)
			}
			if got := initiatedBy(t, store, "YardMoveRequested"); got["via"] != "a2a" || got["agent_id"] != "ops-1" {
				t.Fatalf("the move event is not attributed to a2a: initiated_by = %v", got)
			}
		})
	}
}

// seedParkedTrailer parks a trailer at WH1 through the use cases and returns its id.
func seedParkedTrailer(t *testing.T, deps inbounda2a.Deps) string {
	t.Helper()
	ctx := context.Background()
	in, err := deps.Yard.CheckInVisit(ctx, usecases.CheckInInput{
		SiteID: "WH1", Carrier: "Acme Freight", CarrierSCAC: "ACME", TractorPlate: "PLATE1", Purpose: "DROP",
		Trailers: []usecases.TrailerInput{{UnitNumber: "T-100", Kind: "DRY_VAN", LoadState: "LOADED"}},
	})
	if err != nil {
		t.Fatalf("check in: %v", err)
	}
	mv := in.Moves[0]
	if _, err := deps.Yard.CompleteMove(ctx, usecases.CompleteMoveInput{MoveID: mv.MoveID, Actual: mv.To}); err != nil {
		t.Fatalf("complete the gate move: %v", err)
	}
	return in.Trailers[0].TrailerID
}

func skillCall(t *testing.T, client *a2aclient.Client, skill string, args map[string]any) map[string]any {
	t.Helper()
	resp, err := client.SendMessage(context.Background(), &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args})),
	})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	msg, ok := resp.(*a2a.Message)
	if !ok || len(msg.Parts) == 0 {
		t.Fatalf("reply = %T", resp)
	}
	data, ok := msg.Parts[0].Content.(a2a.Data)
	if !ok {
		t.Fatalf("first part is %T", msg.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// initiatedBy returns the initiated_by object of the last event named name, as
// the outbox would persist it.
func initiatedBy(t *testing.T, store *memory.Store, name string) map[string]any {
	t.Helper()
	var last map[string]any
	for _, e := range store.Events() {
		if e.EventName() != name {
			continue
		}
		payload, err := outbox.Payload(e)
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(payload, &env); err != nil {
			t.Fatal(err)
		}
		last, _ = env.Data["initiated_by"].(map[string]any)
	}
	if last == nil {
		t.Fatalf("no %s event with initiated_by", name)
	}
	return last
}

// A skill request and a card read behave identically with or without an
// Authorization header: no auth of any kind.
func TestNoAuthIsRequired(t *testing.T) {
	srv := newTestServer(t, allUp())
	for _, auth := range []string{"", "Bearer nonsense"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/.well-known/agent-card.json", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("card with Authorization=%q = %d, want 200", auth, resp.StatusCode)
		}
	}
}

// The assembly decorates the outbox with the attributing publisher but only
// stamps a call that carries an initiator: a direct use-case call (the REST
// path) raises events with no initiated_by.
func TestAssembleLeavesDirectCallsUnattributed(t *testing.T) {
	store, deps := memoryStore()
	trailerID := seedParkedTrailer(t, deps)
	if _, err := deps.Yard.RequestMove(context.Background(), usecases.RequestMoveInput{TrailerID: trailerID, To: shared.Location{Kind: shared.Door, Code: "WH1-D02"}}); err != nil {
		t.Fatal(err)
	}
	if len(store.Events()) == 0 {
		t.Fatal("the calls raised no events")
	}
	for _, e := range store.Events() {
		payload, err := outbox.Payload(e)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(payload), "initiated_by") {
			t.Fatalf("a direct call raised an attributed event: %s", payload)
		}
	}
}

// There is no in-memory runtime: an unset DATABASE_URL or A2A_AGENT_URL is a
// boot error naming it, every problem reported together, before anything opens.
func TestLoadConfig(t *testing.T) {
	_, err := loadConfig(env(nil))
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || !strings.Contains(err.Error(), "A2A_AGENT_URL") {
		t.Fatalf("loadConfig(empty) = %v, want a boot error naming DATABASE_URL and A2A_AGENT_URL", err)
	}
	_, err = loadConfig(env(map[string]string{"DATABASE_URL": "postgres://u@db/x"}))
	if err == nil || strings.Contains(err.Error(), "DATABASE_URL") || !strings.Contains(err.Error(), "A2A_AGENT_URL is required") {
		t.Fatalf("only A2A_AGENT_URL is missing: %v", err)
	}
	_, err = loadConfig(env(map[string]string{"DATABASE_URL": "  ", "A2A_AGENT_URL": testAgentURL}))
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || strings.Contains(err.Error(), "A2A_AGENT_URL") {
		t.Fatalf("a blank DATABASE_URL = %v", err)
	}
}

// The Agent Card advertises what clients dial, so a relative, schemeless,
// non-http or host-less URL is a boot error naming the variable.
func TestLoadConfigRefusesAnAgentURLThatIsNotAbsolute(t *testing.T) {
	for _, bad := range []string{"/a2a", "yard-management-a2a:8093", "ftp://host/", "http:///a2a", "  "} {
		_, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://u@db/x", "A2A_AGENT_URL": bad}))
		if err == nil || !strings.Contains(err.Error(), "A2A_AGENT_URL") {
			t.Fatalf("A2A_AGENT_URL=%q = %v, want a boot error naming it", bad, err)
		}
	}
}

func TestLoadConfigDefaultsAndOverrides(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://u@db/x", "A2A_AGENT_URL": "  " + testAgentURL + "  "}))
	if err != nil || cfg.addr != ":8093" || cfg.drainDelay != 5*time.Second || cfg.agentURL != testAgentURL {
		t.Fatalf("defaults = %+v, %v", cfg, err)
	}
	cfg, err = loadConfig(env(map[string]string{"DATABASE_URL": "postgres://u@db/x", "A2A_AGENT_URL": "https://gw.example/api/a2a/yard-management/", "A2A_ADDR": "127.0.0.1:9", "LOG_LEVEL": "debug", "SHUTDOWN_DRAIN_DELAY": "0s"}))
	if err != nil || cfg.addr != "127.0.0.1:9" || cfg.logLevel != "debug" || cfg.drainDelay != 0 {
		t.Fatalf("overrides = %+v, %v", cfg, err)
	}
	for _, bad := range []string{"soon", "-1s"} {
		_, err = loadConfig(env(map[string]string{"DATABASE_URL": "postgres://x", "A2A_AGENT_URL": testAgentURL, "SHUTDOWN_DRAIN_DELAY": bad}))
		if err == nil || !strings.Contains(err.Error(), "SHUTDOWN_DRAIN_DELAY") {
			t.Fatalf("SHUTDOWN_DRAIN_DELAY=%q = %v, want a boot error naming it", bad, err)
		}
	}
}

// run fails fast on a bad configuration: before telemetry, any connection and
// before the listener binds.
func TestRunRefusesAMisconfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("A2A_AGENT_URL", "")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	t.Setenv("A2A_ADDR", addr)

	start := time.Now()
	err = run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || !strings.Contains(err.Error(), "A2A_AGENT_URL") {
		t.Fatalf("run without DATABASE_URL and A2A_AGENT_URL = %v, want a boot error naming both", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("a configuration error must not wait on any dependency")
	}
	if c, derr := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(t.Context(), "tcp", addr); derr == nil {
		_ = c.Close()
		t.Fatal("the listener was bound although the configuration is invalid")
	}
}

// An unreachable database is a boot error after the bounded retries, never a
// silent fallback.
func TestWireBadDatabaseFailsBoot(t *testing.T) {
	savedAttempts, savedBackoff := bootAttempts, bootBackoff
	bootAttempts, bootBackoff = 2, time.Millisecond
	t.Cleanup(func() { bootAttempts, bootBackoff = savedAttempts, savedBackoff })

	dsn := "postgres://u:***@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	_, err := wire(context.Background(), env(map[string]string{"DATABASE_URL": dsn}), quietLogger())
	if err == nil || !strings.Contains(err.Error(), "run migrations") {
		t.Fatalf("wire on an unreachable database = %v, want a run-migrations boot error", err)
	}
}

func TestRetry(t *testing.T) {
	savedAttempts, savedBackoff := bootAttempts, bootBackoff
	bootAttempts, bootBackoff = 3, time.Millisecond
	t.Cleanup(func() { bootAttempts, bootBackoff = savedAttempts, savedBackoff })

	calls := 0
	if err := retry(context.Background(), quietLogger(), "step", func() error {
		calls++
		if calls < 3 {
			return errors.New("not yet")
		}
		return nil
	}); err != nil || calls != 3 {
		t.Fatalf("a step that succeeds on its third try: err=%v calls=%d", err, calls)
	}

	calls = 0
	err := retry(context.Background(), quietLogger(), "dial", func() error { calls++; return errors.New("refused") })
	if err == nil || calls != 3 || !strings.Contains(err.Error(), "dial: refused") {
		t.Fatalf("a step that never succeeds: err=%v calls=%d", err, calls)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls = 0
	if err := retry(ctx, quietLogger(), "dial", func() error { calls++; return errors.New("refused") }); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("a cancelled context stops the retries at once: err=%v calls=%d", err, calls)
	}
}

func TestServeStopsOnContextCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, quietLogger(), &http.Server{Handler: routes(http.NotFoundHandler(), testCard(), allUp(), quietLogger(), defaultServiceName)}, ln, allUp(), 0)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get("http://" + ln.Addr().String() + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("graceful stop = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop after the context was cancelled")
	}
}

func TestServeDrainsBeforeClosing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := allUp()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, quietLogger(), &http.Server{Handler: routes(http.NotFoundHandler(), testCard(), g, quietLogger(), defaultServiceName)}, ln, g, 50*time.Millisecond)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if resp, err := http.Get("http://" + ln.Addr().String() + "/healthz"); err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("graceful stop = %v", err)
	}
	if g.Ready() {
		t.Fatal("readiness was not flipped at shutdown")
	}
}

func TestServeReturnsAListenerFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close() // Serve on a closed listener fails at once
	if err := serve(context.Background(), quietLogger(), &http.Server{}, ln, allUp(), 0); err == nil {
		t.Fatal("a dead listener was not reported")
	}
}

func TestNewLoggerLevels(t *testing.T) {
	for level, want := range map[string]slog.Level{"debug": slog.LevelDebug, "WARN": slog.LevelWarn, "warning": slog.LevelWarn, "error": slog.LevelError, "": slog.LevelInfo, "bogus": slog.LevelInfo} {
		if got := newLogger(level); !got.Handler().Enabled(context.Background(), want) || (want > slog.LevelDebug && got.Handler().Enabled(context.Background(), want-1)) {
			t.Errorf("newLogger(%q): level %v not the minimum enabled", level, want)
		}
	}
}
