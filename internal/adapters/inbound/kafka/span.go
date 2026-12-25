package kafka

import (
	"context"
	"errors"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/claudioed/yard-management/internal/adapters/inbound/kafka"

func messagingAttributes(topic, operation string) trace.SpanStartOption {
	return trace.WithAttributes(
		semconv.MessagingSystemKafka,
		semconv.MessagingDestinationName(topic),
		semconv.MessagingOperationName(operation),
	)
}

// startConsume starts the consumer span of msg, a child of the producer
// context in its headers. It covers handling, retries, dead-lettering and the
// offset commit.
func startConsume(ctx context.Context, msg kafkago.Message) (context.Context, trace.Span) {
	carrier := propagation.MapCarrier{}
	for _, h := range msg.Headers {
		carrier[h.Key] = string(h.Value)
	}
	return otel.Tracer(tracerName).Start(otel.GetTextMapPropagator().Extract(ctx, carrier),
		"kafka.consume "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		messagingAttributes(msg.Topic, "process"))
}

// failSpan marks span failed. reason must already be free of payload values.
func failSpan(span trace.Span, reason string) {
	span.RecordError(errors.New(reason))
	span.SetStatus(codes.Error, reason)
}

// startDeadLetter starts the producer span of a dead-letter publish and puts
// its context in place of the original message's in out.
func startDeadLetter(ctx context.Context, topic string, out *kafkago.Message) (context.Context, trace.Span) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "kafka.publish "+topic,
		trace.WithSpanKind(trace.SpanKindProducer), messagingAttributes(topic, "publish"))
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	for key, value := range carrier {
		replaced := false
		for i := range out.Headers {
			if out.Headers[i].Key == key {
				out.Headers[i].Value, replaced = []byte(value), true
			}
		}
		if !replaced {
			out.Headers = append(out.Headers, kafkago.Header{Key: key, Value: []byte(value)})
		}
	}
	return ctx, span
}
