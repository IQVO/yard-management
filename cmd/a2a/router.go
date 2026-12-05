package main

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	inbounda2a "github.com/claudioed/yard-management/internal/adapters/inbound/a2a"
	inboundhttp "github.com/claudioed/yard-management/internal/adapters/inbound/http"
	"github.com/claudioed/yard-management/internal/adapters/inbound/requestlog"
)

// newRouter builds the HTTP surface of the binary over the wired runtime: the
// real executor and the real Agent Card.
func newRouter(rt *runtime, cfg config, tel telemetryEnv, logger *slog.Logger) http.Handler {
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: cfg.agentURL, Version: tel.serviceVersion})
	return routes(inbounda2a.Handler(inbounda2a.NewExecutor(rt.deps)), card, rt.readiness, logger, tel.serviceName)
}

// routes mounts the A2A handler, the Agent Card and the probes; readiness backs
// /readyz.
//
//   - GET /healthz -> 200 {"status":"ok"} (open; liveness, never flipped by shutdown).
//   - GET /readyz  -> 200 {"status":"ready"}; 503 {"status":"not_ready"} while
//     draining; 503 {"status":"unavailable","failing":[...]} while Postgres is
//     unreachable (same gate as cmd/api, without Kafka: this binary dials none).
//   - GET /.well-known/agent-card.json -> the Agent Card (the discovery
//     contract, ADR 0020).
//   - / and /a2a -> the JSON-RPC handler. Both paths are served: the canonical
//     root and the fleet's <CTX>_A2A_ENDPOINT convention (mirroring cmd/mcp's
//     "/" and "/mcp").
//
// The routes sit behind the fleet observability middleware, in the standard
// order: RequestID, otelchi (a server span named after the route pattern), the
// http.server.request.duration histogram, RequestLogger, Recoverer.
// telemetry.Setup must have run before this call (otelchimetric binds the
// global MeterProvider at construction).
//
// No auth middleware is ever added here (TestNoAuthIsRequired).
func routes(a2aHandler http.Handler, card *a2a.AgentCard, readiness *inboundhttp.Readiness, logger *slog.Logger, serviceName string) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(middleware.Recoverer)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusOK, statusBody{Status: "ok"})
	})
	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		if !readiness.Ready() {
			writeStatus(w, http.StatusServiceUnavailable, statusBody{Status: "not_ready"})
			return
		}
		if failing := readiness.Failing(req.Context()); len(failing) > 0 {
			writeStatus(w, http.StatusServiceUnavailable, statusBody{Status: "unavailable", Failing: failing})
			return
		}
		writeStatus(w, http.StatusOK, statusBody{Status: "ready"})
	})
	r.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	r.Handle("/a2a", a2aHandler)
	r.Handle("/", a2aHandler)
	return r
}

type statusBody struct {
	Status  string   `json:"status"`
	Failing []string `json:"failing,omitempty"`
}

func writeStatus(w http.ResponseWriter, code int, body statusBody) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
