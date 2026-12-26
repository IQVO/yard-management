package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	ce "github.com/cloudevents/sdk-go/v2/event"
	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})
	return rec
}

type oneMessageReader struct {
	msg  kafkago.Message
	done bool
}

func (r *oneMessageReader) FetchMessage(context.Context) (kafkago.Message, error) {
	if r.done {
		return kafkago.Message{}, context.Canceled
	}
	r.done = true
	return r.msg, nil
}
func (r *oneMessageReader) CommitMessages(context.Context, ...kafkago.Message) error { return nil }
func (r *oneMessageReader) Close() error                                             { return nil }

func TestConsumerSpanContinuesTheProducerTraceAndRecordsFailure(t *testing.T) {
	rec := recordSpans(t)
	const parent = "00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01"
	reader := &oneMessageReader{msg: kafkago.Message{
		Topic: "t", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(parent)}},
	}}
	calls := 0
	loop := consumeLoop{
		reader: reader, logger: slog.New(slog.DiscardHandler), name: "test consumer",
		sleep: func(context.Context, time.Duration) error { return nil },
		handle: func(ctx context.Context, _ kafkago.Message) error {
			if !trace.SpanContextFromContext(ctx).IsValid() {
				t.Error("the handler runs outside a span")
			}
			if calls++; calls == 1 {
				return errors.New("database is down")
			}
			return nil
		},
	}
	if err := loop.run(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	s := spans[0]
	if s.Name() != "kafka.consume t" || s.SpanKind() != trace.SpanKindConsumer ||
		s.Parent().TraceID().String() != "0102030405060708090a0b0c0d0e0f10" || s.Status().Code != codes.Error {
		t.Errorf("span %q kind %v parent %v status %v", s.Name(), s.SpanKind(), s.Parent().TraceID(), s.Status())
	}
}

func TestDeadLetterSpanReplacesTheTraceparent(t *testing.T) {
	rec := recordSpans(t)
	out := kafkago.Message{Headers: []kafkago.Header{{Key: "traceparent", Value: []byte("00-old")}}}
	_, span := startDeadLetter(context.Background(), "t.dlq", &out)
	span.End()
	id := rec.Ended()[0].SpanContext()
	want := "00-" + id.TraceID().String() + "-" + id.SpanID().String() + "-01"
	if len(out.Headers) != 1 || string(out.Headers[0].Value) != want {
		t.Errorf("headers = %v, want one traceparent %s", out.Headers, want)
	}
}

func TestDecodeFailureNeverQuotesThePayload(t *testing.T) {
	handler := on(func(context.Context, ce.Event, appointmentData) error { return nil })
	for _, data := range []string{
		`{"window_start":"secret-value"}`,
		`{"version":"secret-value"}`,
		`{"version":987654321987654321987654321}`,
		`["secret-value"]`,
	} {
		e := ce.New()
		e.SetType("x")
		if err := e.SetData(ce.ApplicationJSON, []byte(data)); err != nil {
			t.Fatal(err)
		}
		err := handler(context.Background(), e)
		text := fmt.Sprint(err)
		if err == nil || !strings.Contains(text, "does not decode") ||
			strings.Contains(text, "secret") || strings.Contains(text, "987654321") {
			t.Errorf("%s: %v", data, err)
		}
	}
}
