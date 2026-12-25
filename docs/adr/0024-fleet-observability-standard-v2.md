# ADR 0024: Fleet observability standard v2

## Status

Accepted (2026-12-25). Refines ADR 0017. Observability only: no route, event, topic, schema, migration or auth change.

## Context

ADR 0017 left the Kafka path and Postgres without spans, MCP tool calls without spans, `/readyz` inside traces and metrics, and error
texts that quote input reaching logs, spans and dead-letter headers (the CloudEvents SDK's decode error prints the whole payload).

## Decision

- One HTTP chain, `internal/adapters/httpobs`, on every router; `/healthz` and `/readyz` leave no span, metric or log line.
- Every pool is opened by `internal/adapters/outbound/pgtrace`: `otelpgx` spans and pool statistics, with each error replaced by its
  SQLSTATE before it reaches a span. A fitness test refuses a pool opened any other way.
- The outbox stores the writer's `traceparent`/`tracestate` inside the JSON payload, under `trace`, because the table has no headers
  column. The relay starts a producer span per message and sends the context on; a row without one is relayed as before.
- Consumers start a consumer span per message; a dead-letter publish starts a producer span and carries its context.
- One span per MCP tool call and A2A skill; a client-chosen name that is not ours is `unknown`.
- `internal/application/errdesc` describes errors for logs and spans: Postgres, JSON and time errors never quote their input. A payload
  that does not decode is described by field and kind only, in the dead-letter header too.

## Consequences

- A request's trace now continues into the consumers of the events it raises.
- A dead-lettered outbox row's payload, published verbatim, may carry the `trace` member.
- Error log lines for decoding and Postgres failures carry less detail; the dead-lettered message itself keeps the payload.
