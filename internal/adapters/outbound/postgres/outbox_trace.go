package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// withTrace adds the writing request's W3C context to an outbox payload under
// "trace", so the relay can send it on as message headers. The table has no
// headers column and this change adds no migration. Without a span context the
// payload is returned unchanged.
func withTrace(ctx context.Context, payload []byte) ([]byte, error) {
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	if carrier["traceparent"] == "" {
		return payload, nil
	}
	var env struct {
		Type  string            `json:"type"`
		Data  json.RawMessage   `json:"data"`
		Trace map[string]string `json:"trace,omitempty"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return nil, fmt.Errorf("add the trace context to an outbox payload: %w", err)
	}
	env.Trace = map[string]string{"traceparent": carrier["traceparent"]}
	if state := carrier["tracestate"]; state != "" {
		env.Trace["tracestate"] = state
	}
	return json.Marshal(env)
}
