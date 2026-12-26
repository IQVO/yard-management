// Command a2a is the composition root for the yard-management A2A agent
// (docs/adr/0020-a2a-inbound-adapter.md): it wires env config into the Postgres
// adapters, the adapters into the SAME use cases the REST API and the MCP server
// run, and those into the inbound A2A adapter, then serves Agent2Agent JSON-RPC
// over HTTP with the Agent Card at the well-known path, on real Postgres: there
// is no in-memory mode. It is a third, independent deployable alongside cmd/api
// and cmd/mcp.
//
// The surface is two skills: yard_status (L1, read) and request_yard_move (L3,
// the request_move use case behind the same idempotency guard, attributed
// `initiated_by` {via: a2a}). A write runs in one unit of work with the
// idempotency key and the transactional outbox row it raises, so this binary
// never needs Kafka: the event leaves through the outbox, which cmd/relay
// publishes. It never runs the relay or the consumers.
//
// There is NO auth of any kind (fleet-wide revert 2026-09-11): no keys, no
// bearer checks. Access control is the in-cluster ClusterIP boundary.
//
// Environment:
//
//	A2A_ADDR                listen address (default :8093)
//	A2A_AGENT_URL           REQUIRED. Absolute http(s) URL of this agent's
//	                        JSON-RPC endpoint, advertised on the Agent Card
//	DATABASE_URL            Postgres DSN (REQUIRED; boot error naming it)
//	MIGRATIONS_DATABASE_URL direct DSN for the boot migrations (default DATABASE_URL)
//	SHUTDOWN_DRAIN_DELAY    wait after flipping /readyz before closing (default 5s)
//	LOG_LEVEL               debug|info|warn|error (default info)
//
// GET /healthz is liveness only; GET /readyz is 200 only while the process is
// not draining AND Postgres answers a ping. The JSON-RPC endpoint is served at /
// and at /a2a; the Agent Card at /.well-known/agent-card.json.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	inboundhttp "github.com/claudioed/yard-management/internal/adapters/inbound/http"
	"github.com/claudioed/yard-management/internal/adapters/outbound/telemetry"
	"github.com/claudioed/yard-management/internal/application/errdesc"
)

// shutdownTimeout bounds the HTTP server's graceful drain.
const shutdownTimeout = 10 * time.Second

func main() {
	if err := run(context.Background()); err != nil {
		slog.Error("a2a agent exited with error", "error", errdesc.Describe(err))
		os.Exit(1)
	}
}

// run boots the agent and serves until SIGINT/SIGTERM or until ctx is cancelled
// (the integration test stops the real entry point that way). A misconfiguration
// is refused before anything is opened or bound.
func run(ctx context.Context) error {
	logger := newLogger(os.Getenv(envLogLevel))
	slog.SetDefault(logger)
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	// Telemetry comes up before the router is built (otelchimetric binds the
	// global MeterProvider at construction) and is flushed last.
	tel := loadTelemetryEnv(os.Getenv)
	flushTelemetry, err := startTelemetry(logger, tel)
	if err != nil {
		return err
	}
	defer flushTelemetry()
	rt, err := wire(ctx, os.Getenv, logger)
	if err != nil {
		return err
	}
	// The pool closes LAST, after the HTTP drain.
	defer rt.pool.Close()

	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.addr, err)
	}
	srv := &http.Server{Handler: newRouter(rt, cfg, tel, logger), ReadHeaderTimeout: 5 * time.Second}
	return serve(ctx, logger, srv, ln, rt.readiness, cfg.drainDelay)
}

// serve runs srv on ln until SIGINT/SIGTERM, ctx is cancelled or the listener
// fails, then shuts down in the fleet order: /readyz flips to 503, the drain
// delay passes, the server drains in-flight requests.
func serve(ctx context.Context, logger *slog.Logger, srv *http.Server, ln net.Listener, readiness *inboundhttp.Readiness, drainDelay time.Duration) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("a2a agent listening (JSON-RPC over HTTP)", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errCh:
		return err
	case <-sigCtx.Done():
	}
	readiness.SetNotReady()
	if drainDelay > 0 {
		logger.Info("shutdown: readiness flipped to not-ready; waiting for traffic to drain", "drain_delay", drainDelay.String())
		time.Sleep(drainDelay)
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// newLogger builds the process-wide JSON logger on stdout. LOG_LEVEL maps
// debug|info|warn|error (case-insensitive), defaulting to Info.
func newLogger(level string) *slog.Logger { return newLoggerTo(os.Stdout, level) }

// newLoggerTo writes the JSON logger to w. The handler is wrapped so a record
// written with a span-carrying context (the *Context slog variants) also
// carries trace_id and span_id.
func newLoggerTo(w io.Writer, level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lvl})))
}
