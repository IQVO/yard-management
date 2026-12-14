package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

// failingPages is a Closures copy whose second page read fails.
type failingPages struct{ ports.Closures }

func (f failingPages) EffectiveDoors(ctx context.Context, at time.Time, after string, limit int) ([]string, error) {
	if after != "" {
		return nil, errors.New("page read failed")
	}
	return f.Closures.EffectiveDoors(ctx, at, after, limit)
}

func TestAPageReadFailureKeepsThePlaceFailuresAlreadyCollected(t *testing.T) {
	e := yardEnv()
	start := e.Store.Now().Add(time.Minute)
	for i := 0; i < 100; i++ {
		door := fmt.Sprintf("WH1-A%03d", i)
		must(t, e.Yard.ScheduleClosure(e.Ctx, "ev-"+door, closure("clo-"+door, door, start)))
	}
	e.Store.SetNow(start)
	deps := yardtest.Deps(e.Store)
	deps.Trailers = failingAt{TrailerRepo: deps.Trailers, code: "WH1-A000", err: errors.New("stored row is corrupt")}
	deps.Closures = failingPages{deps.Closures}
	_, err := usecases.New(deps).SweepDoorClosures(e.Ctx)
	if err == nil || !strings.Contains(err.Error(), "page read failed") || !strings.Contains(err.Error(), "WH1-A000: stored row is corrupt") {
		t.Fatalf("both the page failure and the place failure are reported: %v", err)
	}
}
