# ADR 0023: consumer groups wait for their topics before joining

Status: Accepted. Date: 2026-12-14. Additive: no contract, schema, environment variable or readiness change. Applies
the fleet fix first made in inbound-receiving (its ADR 0028) to the Kafka consumers of this repository. It leaves
[ADR 0009](./0009-kafka-consumers.md) (the three consumers, the `Factory` seam, retry and dead letters) as it is; only
WHEN the kafka-go reader is built changes.

## Context

This service runs four group consumers over one production reader seam, `Factory.NewReader` in
`internal/adapters/inbound/kafka/kafka.go`: dock-scheduling, facility-layout and inbound-receiving (`cmd/api`, ADR 0009)
and the analytics consumer over its own `warehouse.yard-management.analytics` topic (`cmd/yard-projector`, ADR 0006).
Every one of those topics is created by its producer's first write (the broker auto-creates on write; this service never
creates a topic), so any of them can be missing when the consumer boots on a fresh cluster. On kafka-go v0.4.51 that is
unrecoverable without a restart:

- `kafkago.NewReader` starts the consumer-group join at **construction**, not at the first fetch.
- kafka-go's group leader tolerates a missing topic and returns a generation with **empty assignments**.
- `WatchPartitionChanges` is off (the default, and this repository's reader), so nothing triggers the rebalance when the
  topic later appears: the heartbeat keeps the empty generation alive and the reader stays silent.

The factory comment claimed the opposite (the connection "opens by the first FetchMessage"), and the runbook worked around
the defect by asking operators to pre-create the yard-domain topics before the first sync. No ADR recorded the limit.

Red-first evidence: `TestEveryConsumerPicksUpItsTopicCreatedAfterStart`
(`internal/adapters/inbound/kafka/topic_wait_integration_test.go`) starts the four real consumers against the
testcontainers Kafka (`confluentinc/confluent-local:7.6.1`, `auto.create.topics.enable=false`) before any of their topics
exist, creates the topics 3 s later and publishes one valid message each. On unmodified `develop` it fails:
`timed out waiting for 1 committed offsets of warehouse.dock-scheduling.events.late-itest-...-0` (after the 90 s helper
timeout); with the wait it passes.

Two near-misses hide the defect on other setups, and the test is built around them:

- On a broker with `auto.create.topics.enable=true` the consumer's own metadata round trips create the topic, so the
  missing-topic window never exists.
- On a fresh cluster the FIRST group join fails for several seconds with `[15] Group Coordinator Not Available` while the
  internal offsets topic bootstraps; a topic appearing inside that window beats the first successful join and masks the
  defect. The test bootstraps the coordinator first (`kafkatest.BootstrapGroupCoordinator`).

## Decision

1. `Factory.NewReader` returns a `lazyReader`. Its first `FetchMessage` awaits `topicWait` (the consumed topic exists with
   a leader) and only then builds the kafka-go reader, once: the join starts inside `kafkago.NewReader`, so the reader
   must not exist before the wait ends. Constructing a consumer still dials nothing and builds no reader. A `Reader`
   injected by a test (`Factory{NewReader: ...}` fakes, `Consumer.Reader` literals) is used as-is, so the unit tests are
   unchanged. Each consumer owns one `lazyReader` over its own topic, so each waits for ITS topic only, in its own goroutine.
2. Wait semantics: capped exponential backoff (250 ms doubling to 5 s), **no upper bound**, one INFO log per ~10 s naming
   the missing topics (`consumed topics do not exist yet; the consumer group has not joined`), and a cancelled context
   returns the context error, the same clean stop a cancelled fetch is. A probe error (broker down at boot) is retried
   exactly like a missing topic.
3. The probe never creates a topic. Each poll uses a FRESH `kafkago.Transport` (a shared transport serves metadata from its
   cached layout and keeps answering "does not exist" after the topic appeared); the transport's own discovery request asks
   for all topics and never names, or auto-creates, a missing one.
4. Topics stay OUT of `/readyz`: readiness keeps checking the broker only. The wait sits in the consumer's fetch path.

## Sites

One production `kafkago.NewReader` site (`Factory.NewReader`), feeding four consumers in two processes. Not sites: the
group-less partition reader of `kafkatest.ReadN` and the throwaway coordinator-bootstrap reader of
`kafkatest.BootstrapGroupCoordinator` (test helpers). The analytics store readers (`analyticsstore.NewReader`) are
Postgres readers.

## Consequences

- A fresh cluster converges without a pod restart and without pre-creating the consumed topics: the sibling's first event
  creates the topic, the wait ends, the group joins, the local copy fills.
- A Kafka outage at boot no longer produces reader dial errors: the wait retries (logging at most every ~10 s). A broker
  going away AFTER a successful join is unchanged: the reader error still returns from `Run`, and the process still exits
  (`a consumer died; shutting down`, `analytics consumer stopped unexpectedly`).
- `Close()` before the first fetch, or during the wait, releases only the dead-letter writer; no reader is built after it.
- The dead-letter topics are a writer concern and are untouched: their writers keep `AllowAutoTopicCreation`.
- The wait is a local copy (no shared module across repositories), as in the other fleet repositories that adopt it.

## Out of scope

- A `/readyz` change (readiness checks the broker, not the topics).
- kafka-go's `WatchPartitionChanges` as the alternative: a broader behavioural change than waiting once at startup, not
  verified against this defect.
- Topic creation by the service.
