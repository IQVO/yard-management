//go:build integration

package postgres_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	// The shared kafkatest helper boots the broker through testcontainers; the
	// blank import keeps the rule visible from every Kafka-touching file.
	_ "github.com/testcontainers/testcontainers-go/modules/kafka"

	outboundkafka "github.com/claudioed/yard-management/internal/adapters/outbound/kafka"
	"github.com/claudioed/yard-management/internal/adapters/outbound/postgres"
	"github.com/claudioed/yard-management/internal/testing/kafkatest"
	"github.com/claudioed/yard-management/internal/testing/pgtest"
)

// The relay sends one row per WriteMessages call (that is what keeps the
// per-aggregate order), so the production writer must not linger on a batch
// that will never fill: with kafka-go's 1s default BatchTimeout the backlog
// drains at about one row per second.
func TestRelayDrainsABacklogThroughTheProductionWriter(t *testing.T) {
	pool := pgtest.NewPool(t)
	ids := make([]string, 25)
	for i := range ids {
		ids[i] = fmt.Sprintf("mv-%d", i)
	}
	rows := publishMoves(t, pool, ids...)
	enc := outboundkafka.NewEncoder()
	enc.EventsTopic = kafkatest.Topic(t, outboundkafka.TopicEvents)
	enc.AnalyticsTopic = kafkatest.Topic(t, outboundkafka.TopicAnalytics)
	enc.DLQTopic = kafkatest.Topic(t, outboundkafka.TopicDLQ)
	sink := outboundkafka.NewRelaySink(strings.Join(kafkatest.Brokers(t), ","))
	t.Cleanup(func() { _ = sink.Close() })
	relay := postgres.NewOutboxRelay(pool, enc, sink,
		postgres.WithLogger(quietLogger()),
		postgres.WithBatchSize(rows),
		postgres.WithMaxAttempts(postgres.DefaultOutboxMaxAttempts),
	)

	start := time.Now()
	n, err := relay.RelayOnce(itctx(t))
	took := time.Since(start)

	if err != nil || n != rows {
		t.Fatalf("published %d of %d: %v", n, rows, err)
	}
	t.Logf("published %d rows in %s (%.1f rows/s)", n, took, float64(n)/took.Seconds())
	if took > 10*time.Second {
		t.Fatalf("draining %d rows took %s, want under 10s", rows, took)
	}
	kafkatest.ReadN(t, enc.AnalyticsTopic, rows, 30*time.Second)
}
