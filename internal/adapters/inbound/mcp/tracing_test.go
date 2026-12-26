package mcp

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

func TestToolCallsRecordOneSpanEach(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })

	ctx := context.Background()
	clientSide, serverSide := mcp.NewInMemoryTransports()
	if _, err := NewServer(Deps{}).Connect(ctx, serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	// Arguments of the wrong type: the SDK refuses them as a tool error.
	_, _ = session.CallTool(ctx, &mcp.CallToolParams{Name: "get_trailer", Arguments: map[string]any{"trailerId": 1}})
	_, _ = session.CallTool(ctx, &mcp.CallToolParams{Name: "secret-value"})

	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	for i, want := range []string{"mcp.tool get_trailer", "mcp.tool unknown"} {
		if spans[i].Name() != want || spans[i].Status().Code != codes.Error {
			t.Errorf("span %d = %q %v, want %q with an error", i, spans[i].Name(), spans[i].Status(), want)
		}
	}
}
