package a2a

import (
	"context"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

func TestUnadvertisedSkillIDNeverNamesTheSpan(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(`{"skill":"secret-value"}`))
	answer(context.Background(), Deps{}, &a2asrv.ExecutorContext{Message: msg})

	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "a2a.skill unknown" || spans[0].Status().Code != codes.Error {
		t.Fatalf("spans = %v", spans)
	}
	for _, a := range spans[0].Attributes() {
		if a.Value.AsString() == "secret-value" {
			t.Errorf("attribute %s carries the client's skill id", a.Key)
		}
	}
}
