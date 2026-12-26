package postgres

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func TestWithTraceStoresTheWritersContext(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })

	payload := []byte(`{"type":"TrailerDocked","data":{"trailer_id":"t-1"}}`)
	got, err := withTrace(context.Background(), payload)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("an untraced write must keep the payload: %s, %v", got, err)
	}

	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled})
	got, err = withTrace(trace.ContextWithSpanContext(context.Background(), sc), payload)
	if err != nil {
		t.Fatal(err)
	}
	want := `"trace":{"traceparent":"00-01000000000000000000000000000000-0200000000000000-01"}`
	if !strings.Contains(string(got), want) || !strings.Contains(string(got), `"data":{"trailer_id":"t-1"}`) {
		t.Fatalf("payload = %s", got)
	}
}
