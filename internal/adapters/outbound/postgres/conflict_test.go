package postgres_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/yard-management/internal/adapters/outbound/postgres"
	"github.com/claudioed/yard-management/internal/application/ports"
)

func TestADeadlockOrASerializationFailureIsATransactionConflict(t *testing.T) {
	for code, want := range map[string]bool{"40P01": true, "40001": true, "23505": false, "57014": false} {
		err := postgres.ConflictAs(fmt.Errorf("save: %w", &pgconn.PgError{Code: code}))
		var pgErr *pgconn.PgError
		if errors.Is(err, ports.ErrTransactionConflict) != want || !errors.As(err, &pgErr) {
			t.Errorf("%s: conflict=%v want %v, driver error kept=%v (%v)", code, errors.Is(err, ports.ErrTransactionConflict), want, errors.As(err, &pgErr), err)
		}
	}
	if err := postgres.ConflictAs(nil); err != nil {
		t.Fatalf("nil stays nil: %v", err)
	}
}
