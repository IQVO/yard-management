package usecases

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

func TestRefusedRelocationLogDropsValuesFromTheCause(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	_ = nonFatal(context.Background(), "D-1", fmt.Errorf("%w: %w", shared.ErrValidation, redactDBError{}))
	if got := buf.String(); strings.Contains(got, "secret") || !strings.Contains(got, "23505") {
		t.Fatalf("logged %q", got)
	}
}

type redactDBError struct{}

func (redactDBError) Error() string    { return "duplicate key value (seal)=(secret)" }
func (redactDBError) SQLState() string { return "23505" }
