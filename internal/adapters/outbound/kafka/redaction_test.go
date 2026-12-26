package kafka_test

import (
	"strings"
	"testing"

	"github.com/claudioed/yard-management/internal/adapters/outbound/kafka"
	"github.com/claudioed/yard-management/internal/application/outbox"
)

// The relay logs Encode's cause on the dead-letter record.
func TestEncodeCauseNeverQuotesTheOutboxPayload(t *testing.T) {
	_, cause, ok := kafka.NewEncoder().Encode(outbox.Row{Payload: []byte("~secret")})
	if ok || strings.Contains(cause, "~") || !strings.Contains(cause, "invalid JSON") {
		t.Fatalf("cause = %q, ok = %v", cause, ok)
	}
}
