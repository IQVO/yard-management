package kafka

import (
	"context"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/yard-management/internal/application/outbox"
)

type captureWriter struct{ msgs []kafkago.Message }

func (w *captureWriter) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	w.msgs = append(w.msgs, msgs...)
	return nil
}

func TestSendRecordsOneProducerSpanPerMessage(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})

	const stored = "00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01"
	writer := &captureWriter{}
	row := outbox.Row{EventID: "e-1", AggregType: "trailer", AggregID: "t-1", Payload: []byte(
		`{"type":"TrailerDocked","data":{},"trace":{"traceparent":"` + stored + `"}}`)}
	traced, cause, ok := NewEncoder().Encode(row)
	if !ok {
		t.Fatal(cause)
	}
	untraced := outbox.Message{Topic: "x", Value: []byte("{}")}
	if err := NewRelaySinkWithWriter(writer).Send(context.Background(), append(traced, untraced)...); err != nil {
		t.Fatal(err)
	}

	spans := rec.Ended()
	if len(spans) != 3 {
		t.Fatalf("spans = %d, want 3", len(spans))
	}
	sent := headerCarrier{&writer.msgs[0]}.Get("traceparent")
	want := "00-0102030405060708090a0b0c0d0e0f10-" + spans[0].SpanContext().SpanID().String() + "-01"
	if sent != want {
		t.Errorf("traceparent = %q, want %q", sent, want)
	}
	if got := (headerCarrier{&writer.msgs[2]}).Get("traceparent"); got != "" {
		t.Errorf("an untraced row must relay without traceparent, got %q", got)
	}
}
