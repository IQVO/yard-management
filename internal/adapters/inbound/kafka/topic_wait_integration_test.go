//go:build integration

package kafka_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/adapters/inbound/kafka"
	"github.com/claudioed/yard-management/internal/testing/kafkatest"
)

// A consumer group that joins while its topic does not exist yet must pick the
// topic up once it appears, without a restart (ADR 0023). Every consumer of
// the service starts BEFORE its topic exists; the topics and one valid message
// each appear afterwards; every group must commit past its message.
//
// The shared broker has topic auto-creation OFF, and the group coordinator is
// bootstrapped BEFORE the consumers start. Both matter:
//
//   - On an auto-creating broker the consumer's own metadata round trips create
//     the topic, so the missing-topic window never exists.
//   - On a fresh cluster the FIRST group join fails for several seconds with
//     "Group Coordinator Not Available" while the internal offsets topic
//     bootstraps; a topic appearing inside that window beats the first
//     SUCCESSFUL join and masks the defect. Bootstrapping the coordinator makes
//     the consumers' joins succeed immediately, while their topics are still
//     missing: kafka-go's leader then assigns no partitions and, with
//     WatchPartitionChanges off, nothing rebalances when a topic comes into being.

// lateConsumer is one consumer under test: its constructor and the valid
// message it must apply once its topic exists.
type lateConsumer struct {
	name, topicPrefix string
	message           func(t *testing.T) []byte
	build             func(t *testing.T, w *world, topic, group string) *kafka.Consumer
}

func lateConsumers() []lateConsumer {
	return []lateConsumer{
		{"dock-scheduling", kafka.DockSchedulingTopic, func(t *testing.T) []byte { return dsBooked(t) }, func(t *testing.T, w *world, topic, group string) *kafka.Consumer {
			return w.dockConsumer(t, topic, group)
		}},
		{"facility", kafka.FacilityTopic, func(t *testing.T) []byte { return flZone(t, "ev-late-zone", "WH1-YARD", "WH1") },
			func(t *testing.T, w *world, topic, group string) *kafka.Consumer {
				return w.facilityConsumer(t, topic, group)
			}},
		{"inbound-receiving", kafka.InboundReceivingTopic, func(t *testing.T) []byte { return irASNRegistered(t) }, func(t *testing.T, w *world, topic, group string) *kafka.Consumer {
			return w.inboundConsumer(t, topic, group)
		}},
		{"analytics", kafka.AnalyticsTopic, func(t *testing.T) []byte {
			return yardEvent(t, "ev-late-visit", "yardvisit", "VisitCheckedIn", "visit-1", aVisitData)
		}, func(t *testing.T, w *world, topic, group string) *kafka.Consumer {
			c, err := kafka.NewAnalyticsConsumerForTopic(factory(t), topic, group, &fakeProjection{}, quietLogger())
			return mustConsumer(t, c, err)
		}},
	}
}

// TestEveryConsumerPicksUpItsTopicCreatedAfterStart is the red-first evidence
// for the topic-existence wait (ADR 0023): on a fresh cluster the sibling
// contexts' topics do not exist until their first event, and kafka-go's reader
// joined against the missing topic and stayed silent.
func TestEveryConsumerPicksUpItsTopicCreatedAfterStart(t *testing.T) {
	w := newWorld(t)
	kafkatest.BootstrapGroupCoordinator(t)

	// No topic is created here on purpose: none may exist when the consumers start.
	late := lateConsumers()
	topics, groups := make([]string, len(late)), make([]string, len(late))
	for i, l := range late {
		topics[i] = fmt.Sprintf("%s.late-itest-%d-%d", l.topicPrefix, time.Now().UnixNano(), i)
		groups[i] = theGroup("late-" + l.name)
		startConsumer(t, l.build(t, w, topics[i], groups[i]))
	}

	// Leave the consumers alone against the missing topics: the group joins
	// succeed (the coordinator is up) and assign nothing.
	time.Sleep(3 * time.Second)

	for i, l := range late {
		kafkatest.CreateTopic(t, topics[i])
		kafkatest.CreateTopic(t, kafka.DeadLetterTopic(topics[i]))
		produce(t, topics[i], "k", l.message(t))
	}
	for i := range late {
		committedPast(t, groups[i], topics[i], 1)
	}
}
