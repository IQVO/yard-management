package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	inbounda2a "github.com/claudioed/yard-management/internal/adapters/inbound/a2a"
	inboundhttp "github.com/claudioed/yard-management/internal/adapters/inbound/http"
	"github.com/claudioed/yard-management/internal/adapters/outbound/postgres"
	"github.com/claudioed/yard-management/internal/adapters/outbound/system"
	"github.com/claudioed/yard-management/internal/application/errdesc"
	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/usecases"
)

// bootAttempts and bootBackoff bound the retries of the first outbound dial: an
// injected pod can see its first connection reset while the sidecar starts.
var (
	bootAttempts = 6
	bootBackoff  = 500 * time.Millisecond
)

// retry runs fn up to bootAttempts times with a doubling pause and returns the
// LAST error; a cancelled ctx stops it at once.
func retry(ctx context.Context, logger *slog.Logger, what string, fn func() error) error {
	var err error
	pause := bootBackoff
	for attempt := 1; attempt <= bootAttempts; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		if attempt == bootAttempts {
			break
		}
		logger.Warn("boot step failed; retrying", "step", what, "attempt", attempt, "error", errdesc.Describe(err))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
		pause *= 2
	}
	return fmt.Errorf("%s: %w", what, err)
}

// runtime is everything the process wires from the environment.
type runtime struct {
	pool      *pgxpool.Pool
	deps      inbounda2a.Deps
	readiness *inboundhttp.Readiness
}

// wire opens Postgres (running the embedded migrations first, on
// MIGRATIONS_DATABASE_URL when set, else DATABASE_URL) and builds the use cases
// and the A2A deps over the real adapters. Like every fleet cmd/mcp it migrates
// on start, so it can boot against a fresh database before cmd/api has:
// golang-migrate's advisory lock makes concurrent starts safe. The caller closes
// the pool after the HTTP server stopped.
func wire(ctx context.Context, getenv func(string) string, logger *slog.Logger) (*runtime, error) {
	databaseURL := getenv(envDatabaseURL)
	if err := retry(ctx, logger, "run migrations", func() error { return postgres.RunMigrations(postgres.MigrationsURL(getenv)) }); err != nil {
		return nil, err
	}
	pool, err := postgres.NewPool(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", envDatabaseURL, err)
	}
	if err := retry(ctx, logger, "ping postgres", func() error { return pool.Ping(ctx) }); err != nil {
		pool.Close()
		return nil, err
	}
	readiness := inboundhttp.NewReadiness(inboundhttp.DefaultReadinessTTL, inboundhttp.DefaultReadinessTimeout,
		inboundhttp.Dependency{Name: "postgres", Check: pool.Ping},
	)
	return &runtime{pool: pool, deps: a2aDeps(pool), readiness: readiness}, nil
}

// a2aDeps wires the skills over the Postgres adapters: the same wiring as
// cmd/api and cmd/mcp, with the events leaving through the transactional outbox.
func a2aDeps(pool *pgxpool.Pool) inbounda2a.Deps {
	uow := postgres.NewUnitOfWork(pool)
	locks := postgres.NewLocks()
	clock := system.NewClock()
	return assemble(yardDeps(pool, uow, locks, clock, postgres.NewOutbox(pool)),
		inbounda2a.IdempotencyDeps{UoW: uow, Store: postgres.NewIdempotencyStore(pool), Locks: locks}, clock)
}

// assemble builds the A2A deps over the ports of the use cases. The events leave
// through the attributing decorator, which stamps `initiated_by` {via: a2a} into
// the data of every event an A2A write raises (ADR 0020); a use case that
// published straight to the outbox would raise unattributed events.
func assemble(d usecases.Deps, idem inbounda2a.IdempotencyDeps, clock ports.Clock) inbounda2a.Deps {
	d.Events = inbounda2a.NewAttributingPublisher(d.Events)
	return inbounda2a.Deps{Yard: usecases.New(d), Clock: clock, Idempotency: idem}
}

// yardDeps wires every port of the use cases to its Postgres adapter, the same
// wiring as cmd/api and cmd/mcp; only the event publisher differs.
func yardDeps(pool *pgxpool.Pool, uow *postgres.UnitOfWork, locks *postgres.Locks, clock *system.Clock, events ports.EventPublisher) usecases.Deps {
	locations, appointments, closures := postgres.NewLocations(pool), postgres.NewAppointments(pool), postgres.NewClosures(pool)
	carriers := postgres.NewCarriers(pool)
	asns, receipts := postgres.NewAsns(pool), postgres.NewReceipts(pool)
	return usecases.Deps{
		UoW: uow, Visits: postgres.NewVisits(pool), Trailers: postgres.NewTrailers(pool), Moves: postgres.NewMoves(pool),
		Checks: postgres.NewChecks(pool), Policies: postgres.NewPolicies(pool),
		Inspections: postgres.NewInspections(pool), Templates: postgres.NewTemplates(pool),
		Locations: locations, Appointments: appointments, Closures: closures, Carriers: carriers, Asns: asns, Receipts: receipts,
		Locks: locks, Processed: postgres.NewProcessedEvents(pool),
		ApptFeed: appointments, LocationFeed: locations, ClosureFeed: closures, CarrierFeed: carriers, AsnFeed: asns, ReceiptFeed: receipts,
		Events: events, IDs: system.NewIDGen(), Clock: clock,
	}
}
