package httpobs

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

func TestUseObservability(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })

	var logs bytes.Buffer
	r := chi.NewRouter()
	UseObservability(r, "svc", slog.New(slog.NewJSONHandler(&logs, nil)))
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	for _, p := range []string{"/healthz", "/readyz", "/moves"} {
		r.Get(p, ok)
	}
	get := func(target string) {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}

	get("/healthz")
	get("/readyz")
	if len(rec.Ended()) != 0 || logs.Len() != 0 {
		t.Fatalf("probes left %d spans and logs %q", len(rec.Ended()), logs.String())
	}

	get("/moves?hostlerRef=person-7&tractorPlate=ABC1D23")
	if len(rec.Ended()) != 1 || !strings.Contains(logs.String(), `"route":"/moves"`) {
		t.Fatalf("spans = %d, logs = %q", len(rec.Ended()), logs.String())
	}
	dump := fmt.Sprint(rec.Ended()[0].Name(), rec.Ended()[0].Attributes()) + logs.String()
	if strings.Contains(dump, "person-7") || strings.Contains(dump, "ABC1D23") {
		t.Fatalf("the query string leaked: %s", dump)
	}
}
