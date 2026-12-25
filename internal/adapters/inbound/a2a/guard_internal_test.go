package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
)

// --- the idempotency guard over scripted ports -----------------------------

type fakeStore struct {
	records   map[string]views.IdempotencyRecord
	lookups   int
	hideFirst bool // the pre-lookup misses although the key is stored: a concurrent writer won
	lookupErr error
	saveErr   error
}

func (f *fakeStore) Lookup(_ context.Context, key string) (views.IdempotencyRecord, bool, error) {
	f.lookups++
	if f.lookupErr != nil {
		return views.IdempotencyRecord{}, false, f.lookupErr
	}
	if f.hideFirst && f.lookups == 1 {
		return views.IdempotencyRecord{}, false, nil
	}
	rec, ok := f.records[key]
	return rec, ok, nil
}

func (f *fakeStore) Save(_ context.Context, rec views.IdempotencyRecord) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.records[rec.Key] = rec
	return nil
}

type fakeUoW struct{}

func (fakeUoW) Do(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type fakeLocks struct{ err error }

func (l fakeLocks) Lock(context.Context, ...string) error { return l.err }

var epoch = func() time.Time { return time.Date(2026, 11, 5, 14, 0, 0, 0, time.UTC) }

func guard(store *fakeStore, locks fakeLocks) IdempotencyDeps {
	return IdempotencyDeps{UoW: fakeUoW{}, Store: store, Locks: locks}
}

func newStore() *fakeStore { return &fakeStore{records: map[string]views.IdempotencyRecord{}} }

func run1(t *testing.T, d IdempotencyDeps, key, fp string, fn func(context.Context) (string, error)) (string, bool, error) {
	t.Helper()
	return keyed(context.Background(), d, epoch, key, fp, fn)
}

func TestKeyedRunsOnceAndReplays(t *testing.T) {
	store := newStore()
	d := guard(store, fakeLocks{})
	calls := 0
	fn := func(context.Context) (string, error) { calls++; return "answer", nil }

	out, replayed, err := run1(t, d, "k", "fp", fn)
	if out != "answer" || replayed || err != nil {
		t.Fatalf("first = %q %v %v", out, replayed, err)
	}
	out, replayed, err = run1(t, d, "k", "fp", fn)
	if out != "answer" || !replayed || err != nil || calls != 1 {
		t.Fatalf("replay = %q %v %v calls=%d", out, replayed, err, calls)
	}
	if _, _, err = run1(t, d, "k", "other", fn); !errors.Is(err, errKeyReused) {
		t.Fatalf("other fingerprint = %v, want key-reused", err)
	}
	if _, _, err = run1(t, d, "bad\nkey", "fp", fn); !errors.Is(err, errInvalidKey) {
		t.Fatalf("bad key = %v", err)
	}
}

// A concurrent writer that commits between the pre-lookup and the lock: the
// call replays what that writer stored instead of running the skill again.
func TestKeyedReplaysAConcurrentWritersAnswer(t *testing.T) {
	store := newStore()
	body, _ := json.Marshal("first")
	store.records["k"] = views.IdempotencyRecord{Key: "k", Fingerprint: "fp", Status: storedOK, Body: body}
	store.hideFirst = true
	ran := false
	out, replayed, err := run1(t, guard(store, fakeLocks{}), "k", "fp", func(context.Context) (string, error) { ran = true; return "second", nil })
	if out != "first" || !replayed || err != nil || ran {
		t.Fatalf("out=%q replayed=%v err=%v ran=%v", out, replayed, err, ran)
	}
}

func TestKeyedStoresAFinalRefusalAndReplaysIt(t *testing.T) {
	store := newStore()
	d := guard(store, fakeLocks{})
	fn := func(context.Context) (string, error) { return "", shared.Invalid("reason must be one of ...") }

	_, replayed, err := run1(t, d, "k", "fp", fn)
	if replayed || !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("first refusal = replayed %v, %v", replayed, err)
	}
	_, replayed, err = run1(t, d, "k", "fp", func(context.Context) (string, error) { t.Fatal("must not rerun"); return "", nil })
	var stored *refusal
	if !replayed || !errors.As(err, &stored) || stored.slug != "validation" || stored.status != 422 {
		t.Fatalf("replayed refusal = %v, %v", replayed, err)
	}
	if p := problemFromError(context.Background(), err); p.Status != 422 || !strings.HasSuffix(p.Type, "/validation") || p.Title != "Validation failed" || !strings.Contains(p.Detail, "reason must be") {
		t.Fatalf("problem = %+v", p)
	}
	if stored.Error() == "" {
		t.Fatal("a refusal has a message")
	}
}

// Two callers refuse the same key at once: the one that stores second replays
// the first's refusal.
func TestKeyedRefusalLosesTheRaceToAStoredAnswer(t *testing.T) {
	store := newStore()
	refused := func(context.Context) (string, error) { return "", shared.Invalid("x") }
	body, _ := json.Marshal(storedRefusal{Slug: "validation", Detail: "winner"})
	// The first Lookup (pre-lookup) misses, the claim inside the first unit finds
	// nothing, the refusal's own unit finds the winner's record.
	calls := 0
	racing := &racingStore{fakeStore: store, onLookup: func(n int) (views.IdempotencyRecord, bool) {
		calls++
		if n >= 3 {
			return views.IdempotencyRecord{Key: "k", Fingerprint: "fp", Status: 422, Body: body}, true
		}
		return views.IdempotencyRecord{}, false
	}}
	_, _, err := keyed(context.Background(), IdempotencyDeps{UoW: fakeUoW{}, Store: racing, Locks: fakeLocks{}}, epoch, "k", "fp", refused)
	var stored *refusal
	if !errors.As(err, &stored) || stored.detail != "winner" || calls < 3 {
		t.Fatalf("err = %v (lookups %d), want the winner's stored refusal", err, calls)
	}
}

type racingStore struct {
	*fakeStore
	n        int
	onLookup func(n int) (views.IdempotencyRecord, bool)
}

func (r *racingStore) Lookup(_ context.Context, _ string) (views.IdempotencyRecord, bool, error) {
	r.n++
	rec, ok := r.onLookup(r.n)
	return rec, ok, nil
}

func TestKeyedSurfacesPortFailures(t *testing.T) {
	boom := errors.New("boom")
	ok := func(context.Context) (string, error) { return "x", nil }

	store := newStore()
	store.lookupErr = boom
	if _, _, err := run1(t, guard(store, fakeLocks{}), "k", "fp", ok); !errors.Is(err, boom) {
		t.Fatalf("lookup failure = %v", err)
	}
	if _, _, err := run1(t, guard(newStore(), fakeLocks{err: boom}), "k", "fp", ok); !errors.Is(err, boom) {
		t.Fatalf("lock failure = %v", err)
	}
	store = newStore()
	store.saveErr = boom
	if _, _, err := run1(t, guard(store, fakeLocks{}), "k", "fp", ok); !errors.Is(err, boom) {
		t.Fatalf("save failure = %v", err)
	}
	// a failure that is no catalogue error is never stored: the key stays free
	store = newStore()
	if _, _, err := run1(t, guard(store, fakeLocks{}), "k", "fp", func(context.Context) (string, error) { return "", boom }); !errors.Is(err, boom) || len(store.records) != 0 {
		t.Fatalf("unexpected failure = %v, stored %d", err, len(store.records))
	}
	// the refusal's own unit fails to store
	store = newStore()
	failing := &failAfterStore{fakeStore: store}
	_, _, err := keyed(context.Background(), IdempotencyDeps{UoW: fakeUoW{}, Store: failing, Locks: fakeLocks{}}, epoch, "k", "fp",
		func(context.Context) (string, error) { return "", shared.Invalid("x") })
	if err == nil || err.Error() != "boom" {
		t.Fatalf("refusal storage failure = %v, want the store's error", err)
	}
}

type failAfterStore struct{ *fakeStore }

func (f *failAfterStore) Save(context.Context, views.IdempotencyRecord) error {
	return errors.New("boom")
}

func TestReplayOfACorruptRecordIsAnError(t *testing.T) {
	store := newStore()
	store.records["k"] = views.IdempotencyRecord{Key: "k", Fingerprint: "fp", Status: storedOK, Body: []byte("{")}
	if _, _, err := run1(t, guard(store, fakeLocks{}), "k", "fp", nil); err == nil {
		t.Fatal("a corrupt stored answer must fail, not answer")
	}
	store.records["k"] = views.IdempotencyRecord{Key: "k", Fingerprint: "fp", Status: 409, Body: []byte("{")}
	if _, _, err := run1(t, guard(store, fakeLocks{}), "k", "fp", nil); err == nil {
		t.Fatal("a corrupt stored refusal must fail, not answer")
	}
}

func TestFingerprintIgnoresCallArgumentsAndRejectsUnmarshalable(t *testing.T) {
	a, _ := fingerprint("s", map[string]any{"x": 1, "agentId": "a"}, callArgKeys)
	b, _ := fingerprint("s", map[string]any{"x": 1, "agentId": "b", "idempotencyKey": "k"}, callArgKeys)
	if a != b {
		t.Fatal("attribution and key must not change the fingerprint")
	}
	if c, _ := fingerprint("t", map[string]any{"x": 1}, callArgKeys); c == a {
		t.Fatal("another skill must not share a fingerprint")
	}
	if _, err := fingerprint("s", func() {}, nil); err == nil {
		t.Fatal("an unmarshalable argument must fail")
	}
	if _, err := fingerprint("s", "not an object", nil); err == nil {
		t.Fatal("a non-object argument must fail")
	}
}

// --- attribution ------------------------------------------------------------

type fakeEvent struct{ shared.Header }

func (fakeEvent) EventName() string            { return "X" }
func (fakeEvent) Entity() string               { return "x" }
func (fakeEvent) AggregateID() string          { return "1" }
func (fakeEvent) OccurredAt() time.Time        { return epoch() }
func (fakeEvent) MarshalJSON() ([]byte, error) { return []byte(`[1]`), nil }

type badEvent struct{ fakeEvent }

func (badEvent) MarshalJSON() ([]byte, error) { return nil, errors.New("no") }

func TestAttributedEventRefusesAnEventWhoseDataIsNotAnObject(t *testing.T) {
	by, _ := newInitiator("", "", "")
	if _, err := (attributed{Event: fakeEvent{}, by: by}).MarshalJSON(); err == nil || !strings.Contains(err.Error(), "not a JSON object") {
		t.Fatalf("err = %v", err)
	}
	if _, err := (attributed{Event: badEvent{}, by: by}).MarshalJSON(); err == nil {
		t.Fatal("a failing event must fail")
	}
}

// --- ranking and mapping details ---------------------------------------------

func TestRankExceptionsTieBreaksAndUnknownReasons(t *testing.T) {
	now := epoch()
	held := func(id, unit, reason string, arrived time.Duration) views.Trailer {
		return views.Trailer{TrailerID: id, UnitNumber: unit, State: "PARKED", Hold: &reason, ArrivedAt: now.Add(-arrived)}
	}
	got := rankExceptions([]views.Trailer{
		held("c", "T-C", "QUALITY", time.Hour),
		held("b", "T-B", "BRAND_NEW", 5*time.Hour), // unknown reason: listed, ranked last of the holds
		held("a", "T-A", "QUALITY", time.Hour),     // same weight and minutes as c: id decides
		held("d", "T-D", "QUALITY", 2*time.Hour),   // longer on site than a and c
	}, nil, now)
	var order []string
	for _, e := range got {
		order = append(order, e.TrailerID)
	}
	if strings.Join(order, "") != "dacb" {
		t.Fatalf("order = %v, want d a c b", order)
	}
	for i, e := range got {
		if e.Rank != i+1 {
			t.Fatalf("rank %d at index %d", e.Rank, i)
		}
	}
}

func TestRankExceptionsOverdueAndLeaseOfAMoveWithoutItsTrailerInTheList(t *testing.T) {
	now := epoch()
	due := now.Add(-30 * time.Minute)
	lease := now.Add(-5 * time.Minute)
	got := rankExceptions(nil, []views.Move{
		{MoveID: "mv-2", TrailerID: "t2", State: "CLAIMED", Priority: views.Priority{Band: 5, DueBy: &due}, LeaseExpiresAt: &lease, To: shared.Location{Kind: shared.Door, Code: "D1"}},
		{MoveID: "mv-1", TrailerID: "t1", State: "REQUESTED", Priority: views.Priority{Band: 5, DueBy: &due}, To: shared.Location{Kind: shared.Door, Code: "D1"}},
		{MoveID: "mv-3", TrailerID: "t3", State: "COMPLETED", Priority: views.Priority{Band: 5, DueBy: &due}},
	}, now)
	if len(got) != 3 {
		t.Fatalf("exceptions = %+v, want overdue mv-1, overdue mv-2, lease mv-2", got)
	}
	if got[0].MoveID != "mv-1" || got[1].MoveID != "mv-2" || got[0].Kind != kindMoveOverdue || got[2].Kind != kindLeaseExpired {
		t.Fatalf("exceptions = %+v", got)
	}
	if !strings.Contains(got[0].Detail, "t1") {
		t.Fatalf("a move whose trailer is unknown is named by its trailer id: %q", got[0].Detail)
	}
}

func TestDepartedTrailerDwellStopsAtDeparture(t *testing.T) {
	arrived := epoch().Add(-3 * time.Hour)
	left := epoch().Add(-time.Hour)
	dto := toTrailerDTO(views.Trailer{TrailerID: "t", UnitNumber: "T", State: "DEPARTED", ArrivedAt: arrived, DepartedAt: &left}, epoch())
	if dto.DwellMinutes != 120 || dto.DepartedAt == nil {
		t.Fatalf("dto = %+v", dto)
	}
	if got := dto.summary(); !strings.Contains(got, "in motion") || !strings.Contains(got, "120 min") {
		t.Fatalf("summary = %q", got)
	}
	if minutesBetween(epoch(), arrived) != 0 {
		t.Fatal("a negative span is zero minutes")
	}
}

func TestProblemCatalogueHelpers(t *testing.T) {
	if _, ok := replayOf(errors.New("x")); ok {
		t.Fatal("an unknown error has no replay class")
	}
	if titleOf("not-in-the-catalogue") != "not-in-the-catalogue" {
		t.Fatal("an unknown slug is its own title")
	}
	if got := (moveDTO{MoveID: "m", State: "REQUESTED"}).summary(true); !strings.Contains(got, "replay") {
		t.Fatalf("summary = %q", got)
	}
}
