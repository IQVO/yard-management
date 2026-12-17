//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/claudioed/yard-management/internal/adapters/outbound/postgres"
	"github.com/claudioed/yard-management/internal/testing/pgtest"
)

// Migration 0008 (ADR 0022) is additive: a trailer written by the previous
// release loads as never flagged as displaced, a displacement marker is then
// storable, and going down drops only the two new columns.
func TestMigration0008KeepsExistingRowsAndGoesDown(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m, err := postgres.Migrator(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Migrate(7); err != nil {
		t.Fatalf("migrate to 7: %v", err)
	}
	pool := pgtest.Open(t, url)
	if err := pgtest.Exec(pool, oldTrailerRow, "trl-old-1", "TR-1", "DRY_VAN", "SL-1", "INTACT"); err != nil {
		t.Fatalf("insert the old trailer: %v", err)
	}
	if err := m.Migrate(8); err != nil {
		t.Fatalf("migrate to 8: %v", err)
	}

	tr, err := postgres.NewTrailers(pool).FindByID(context.Background(), "trl-old-1")
	if err != nil {
		t.Fatalf("the old trailer loads: %v", err)
	}
	if at, from := tr.DisplacementFlaggedAt(); !at.IsZero() || from != "" {
		t.Fatalf("an old trailer was never flagged: %v %q", at, from)
	}
	if err := pgtest.Exec(pool, `UPDATE trailers SET displaced_at = now(), displaced_from = 'WH1-D01' WHERE trailer_id = 'trl-old-1'`); err != nil {
		t.Fatalf("a displacement marker must be storable: %v", err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("down: %v", err)
	}
	var cols, rows int
	pgtest.Scan(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'trailers' AND column_name IN ('displaced_at', 'displaced_from')`, nil, &cols)
	pgtest.Scan(t, pool, `SELECT count(*) FROM trailers WHERE trailer_id = 'trl-old-1'`, nil, &rows)
	if cols != 0 || rows != 1 {
		t.Fatalf("%d columns of 0008 left after down, %d rows kept", cols, rows)
	}
	if err := m.Migrate(8); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
