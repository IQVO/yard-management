# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzRequestMoveArgs` | `internal/adapters/inbound/a2a` | FuzzRequestMoveArgs: any bytes as the arguments of request_yard_move never panic; a document that passes the strict decode and require() names a trailer, a destination kind and a code; otherwise the answer is a 400 problem. |
| `FuzzDecodeCursor` | `internal/adapters/inbound/mcp` | FuzzDecodeCursor: never panics; an accepted cursor has a non-empty id and re-encodes to a cursor that decodes to the same key. |
| `FuzzDecodeOptionalJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | FuzzDecodeOptionalJSONAcceptsOnlyOneJSONValue: any request body either decodes or is rejected; an accepted body is exactly one JSON value (trailing data, including a stray closing bracket, is never accepted). |
| `FuzzContainsNULAgreesWithJSONStrings` | `internal/adapters/inbound/http` | FuzzContainsNULAgreesWithJSONStrings: containsNUL never panics on any bytes, and for a JSON string it agrees with the string itself (raw NUL byte or the \u0000 escape found; an escaped backslash followed by "u0000" is not a NUL). |
| `FuzzDecodeCursor` | `internal/adapters/inbound/http/page` | FuzzDecodeCursor: any string is either rejected with ErrInvalidCursor or decodes to a position with a non-empty id that re-encodes to a cursor decoding to the same position. |
| `FuzzLimitAndCursorQuery` | `internal/adapters/inbound/http/page` | FuzzLimitAndCursorQuery: any raw query string never panics the query readers, and Limit only ever returns a value inside 1..MaxLimit. |
| `FuzzConsumersHandleEventData` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleEventData: a well-formed CloudEvents 1.0 envelope of any handled type around ANY data never panics a consumer and is either consumed (nil) or poison, never transient. |
| `FuzzConsumersHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleRawMessage: any bytes on the topic never panic a consumer; a message that is not a CloudEvents 1.0 envelope is logged and committed past (nil), never dead-lettered. |
| `FuzzNewUnitNumber` | `internal/domain/shared` | FuzzNewUnitNumber: never panics; an accepted number is returned as given and an accepted container number carries the ISO 6346 scheme and a correct check digit. |
| `FuzzValidateSCAC` | `internal/domain/shared` | FuzzValidateSCAC: accepted codes are empty or 2..4 upper-case ASCII letters. |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestIdempotencyKeyShapeProp` | `internal/adapters/inbound/a2a` | TestIdempotencyKeyShapeProp: 1..128 printable ASCII characters are valid; an empty key, one longer than 128, or any key holding a control, DEL or non-ASCII character is not. |
| `TestRequireNamesEveryMissingArgumentProp` | `internal/adapters/inbound/a2a` | TestRequireNamesEveryMissingArgumentProp: require() is nil exactly when the trailer id, the destination kind and the destination code are all non-blank, and otherwise names each missing one. |
| `TestFingerprintIgnoresAttributionProp` | `internal/adapters/inbound/a2a` | TestFingerprintIgnoresAttributionProp: the fingerprint of request_yard_move is a function of the business arguments only: not of the key or the attribution, but of every other argument. |
| `TestIdempotencyKeyShapeProp` | `internal/adapters/inbound/mcp` | TestIdempotencyKeyShapeProp: 1..128 printable ASCII characters are valid; an empty key, one longer than 128, or any key holding a control, DEL or non-ASCII character is not. |
| `TestCursorRoundTripProp` | `internal/adapters/inbound/mcp` | TestCursorRoundTripProp: decodeCursor(encodeCursor(k)) is k (the instant normalised to UTC) for every key with a non-empty id; the empty cursor is the first page. |
| `TestPageParamsProp` | `internal/adapters/inbound/mcp` | TestPageParamsProp: 0 means the default, 1..MaxPageSize is kept, everything else is refused with errInvalidLimit; a refused cursor is errInvalidCursor and never a partial answer. |
| `TestFingerprintProp` | `internal/adapters/inbound/mcp` | TestFingerprintProp: the fingerprint ignores the idempotency key and the attribution, depends on the tool and on every business argument, and is stable. |
| `TestCursorRoundTripProp` | `internal/adapters/inbound/http/page` | TestCursorRoundTripProp: Decode(Encode(p)) == p for every position with a non-empty id. |
| `TestPagesConcatenateToTheFullListProp` | `internal/adapters/inbound/http/page` | TestPagesConcatenateToTheFullListProp: walking a keyset-ordered collection page by page returns every row once, in order, never more than `limit` per page, and ends on a page without a cursor. |
| `TestLimitProp` | `internal/adapters/inbound/http/page` | TestLimitProp: Limit accepts exactly the integers 1..MaxLimit and rejects everything else. |
| `TestFindMissingCheckOutsProp` | `internal/domain/yardplan` | TestFindMissingCheckOutsProp: every open visit is exactly one of gap, unjudged or within its limit; a gap is strictly over the limit by OverMinutes = minutes - limit > 0; the gaps are the most-over first, then by id; the input is  |
| `TestClockRemainingProp` | `internal/domain/yardplan` | TestClockRemainingProp: remaining time is the limit minus the dwell (free time wins over the kind threshold), BasisNone gives 0, and it never grows as the dwell grows. |
| `TestDwellMinutesProp` | `internal/domain/yardplan` | TestDwellMinutesProp: whole minutes, never negative, additive over a split point. |
| `TestFindUnseenOnBoardProp` | `internal/domain/yardplan` | TestFindUnseenOnBoardProp: one row per unit, never a unit on the board or a blank one, the latest sighting wins, newest first. |
| `TestReconcileProp` | `internal/domain/yardcheck` | TestReconcileProp: the reconciliation is exactly the documented partition. A perfect sighting reports nothing; every location with a different unit reports its recorded trailer unless it was found elsewhere; a trailer is never bot |
| `TestReconcilePerfectSightingProp` | `internal/domain/yardcheck` | TestReconcilePerfectSightingProp: observing exactly the model finds no discrepancy. |
| `TestMoveLeaseModelProp` | `internal/domain/yardmove` | TestMoveLeaseModelProp: random claim / expire / complete / cancel sequences agree with the model; only the lease holder completes a hostler move; terminal moves stay terminal. |
| `TestBandForMinutesProp` | `internal/domain/yardmove` | TestBandForMinutesProp: the priority band is 1..9 and never improves as the due time moves away. |
| `TestISO6346CheckDigitProp` | `internal/domain/shared` | TestISO6346CheckDigitProp: a body with its computed check digit is an accepted container number (and keeps the ISO6346 scheme); any other final digit is refused with ErrInvalidUnitNumber; a body without the check digit is refused  |
| `TestFreeFormUnitNumberProp` | `internal/domain/shared` | TestFreeFormUnitNumberProp: a non-container unit keeps any non-blank, NUL-free text of at most 64 characters exactly as given, with no scheme. |
| `TestSealClassOrderProp` | `internal/domain/shared` | TestSealClassOrderProp: Satisfies is the I < S < H order: reflexive, transitive, no minimum is always met, an absent class never meets a minimum, and RequireSealClass agrees with it. |
| `TestParsersAcceptOnlyWhatTheyDefineProp` | `internal/domain/shared` | TestParsersAcceptOnlyWhatTheyDefineProp: every parser either refuses with its sentinel error or returns a value that is valid and equal to the input text (no normalisation), for any string. |
| `TestTrailerLifecycleModelProp` | `internal/domain/trailer` | TestTrailerLifecycleModelProp: any sequence of commands, in any order, with valid and invalid arguments, keeps the aggregate equal to the documented model. |
| `TestTrailerDepartedIsTerminalProp` | `internal/domain/trailer` | TestTrailerDepartedIsTerminalProp: once DEPARTED, no movement or door command is accepted. |
| `TestTrailerDwellProp` | `internal/domain/trailer` | TestTrailerDwellProp: the dwell is the whole minutes since arrival, never negative, and the dwell alert is raised at most once and only at or past the threshold. |

## Not covered, and why

- Aggregates and consumers not listed above have example and BDD tests only; they are the next targets.
- Projector replay and database-backed behaviour: integration tests (testcontainers) cover them.

## Findings

- Fixed (kit): decodeStrict (a2a) and decodeJSON (http) used dec.More() to reject trailing data; it is false before a closing bracket, so a body such as {}} was accepted. The second token must now be io.EOF (pure bug fix; also covers decodeOptionalJSON).
- Observation: no retryable error is reachable in the Kafka consumers with never-failing fakes; with a dead-letter writer wired every refusal of the dock-scheduling, facility, inbound-receiving and analytics consumers is a poison marker (nil otherwise), so FuzzConsumers... allows exactly nil or the poison marker and no other error.
- Observation: no behaviour contract was changed. Mutation check: 25 deliberate breaks of the code under test (guards, orderings, limits, check digits, cursor, fingerprint) were each caught by a property or fuzz target; two weak first drafts (RecordSealWith without class arguments, the page limit boundary) were strengthened until they failed.
