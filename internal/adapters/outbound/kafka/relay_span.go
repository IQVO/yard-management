package kafka

import (
	"context"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/yard-management/internal/application/errdesc"
)

const tracerName = "github.com/claudioed/yard-management/internal/adapters/outbound/kafka"

// headerCarrier adapts Kafka headers to the OTel propagator; Set replaces.
type headerCarrier struct{ msg *kafkago.Message }

func (c headerCarrier) Get(key string) string {
	for _, h := range c.msg.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func (c headerCarrier) Set(key, value string) {
	for i, h := range c.msg.Headers {
		if h.Key == key {
			c.msg.Headers[i].Value = []byte(value)
			return
		}
	}
	c.msg.Headers = append(c.msg.Headers, kafkago.Header{Key: key, Value: []byte(value)})
}

func (c headerCarrier) Keys() []string {
	keys := make([]string, len(c.msg.Headers))
	for i, h := range c.msg.Headers {
		keys[i] = h.Key
	}
	return keys
}

// startPublish starts the producer span of msg, a child of the context stored
// with the row. A message that carried a context is sent with the producer
// span's instead; one without is sent unchanged.
func startPublish(ctx context.Context, msg *kafkago.Message) trace.Span {
	carrier := headerCarrier{msg}
	traced := carrier.Get("traceparent") != ""
	propagator := otel.GetTextMapPropagator()
	spanCtx, span := otel.Tracer(tracerName).Start(propagator.Extract(ctx, carrier), "kafka.publish "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingOperationName("publish"),
		))
	if traced {
		propagator.Inject(spanCtx, carrier)
	}
	return span
}

func endPublish(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, errdesc.Describe(err))
	}
	span.End()
}
