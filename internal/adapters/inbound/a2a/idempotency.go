package a2a

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/views"
)

// maxIdempotencyKeyLen is the longest accepted idempotencyKey (the REST
// Idempotency-Key bound).
const maxIdempotencyKeyLen = 128

// validIdempotencyKey reports whether key is 1-128 printable ASCII characters.
func validIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > maxIdempotencyKeyLen {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

// IdempotencyDeps are the ports of the idempotency guard of the write skill. It
// is the REST Idempotency-Key middleware (and the MCP idempotencyKey guard) over
// the same store: the key is REQUIRED, the skill runs in the same unit of work as
// the stored answer, so the skill's writes, the outbox rows and the key commit or
// roll back together.
type IdempotencyDeps struct {
	UoW   ports.UnitOfWork
	Store ports.IdempotencyStore
	// Locks serialises two calls that carry the same key: the second waits for
	// the first to commit and then replays its answer.
	Locks ports.LocationLock
}

// Stored answers: a success is status 200 with the JSON of the answer; a refusal
// is the status of its REST problem with {"slug", "detail"}.
const storedOK = 200

type storedRefusal struct {
	Slug   string `json:"slug"`
	Detail string `json:"detail"`
}

// The outcomes that end the unit of work early.
var (
	errReplayStored = errors.New("idempotency: the key already has an answer")
	errRefused      = errors.New("idempotency: the skill refused the call")
)

// lockName is the advisory-lock name of a key (the REST adapter's).
func lockName(key string) string { return "idempotency-key/" + key }

// fingerprint identifies a call: the skill and its business arguments, without
// the idempotency key and the attribution (the same logical request retried by
// another agent id still replays). The "A2A" prefix keeps a key used on this
// surface from replaying an answer stored by another one.
func fingerprint(skill string, args any, callKeys []string) (string, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	for _, k := range callKeys {
		delete(m, k)
	}
	canon, err := json.Marshal(m) // map keys are sorted: a canonical form
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte("A2A "+skill+"\n"), canon...))
	return hex.EncodeToString(sum[:]), nil
}

// keyed runs fn exactly once per key:
//
//   - a success commits with its key and a replay returns it (replayed true);
//   - a FINAL refusal (an error of the catalogue whose replay class says so)
//     rolls the skill's partial writes back and is stored on its own, so the same
//     key and arguments replay the same refusal;
//   - a RETRYABLE refusal (ADR 0019) and any other error roll everything back and
//     are never stored: the same key can retry the real work;
//   - the same key with other arguments is idempotency-key-reused.
func keyed[Out any](ctx context.Context, d IdempotencyDeps, now func() time.Time, key, fp string, fn func(context.Context) (Out, error)) (out Out, replayed bool, err error) {
	if !validIdempotencyKey(key) {
		return out, false, errInvalidKey
	}
	c := &keyedCall[Out]{d: d, now: now, key: key, fp: fp}
	if rec, ok, err := d.Store.Lookup(ctx, key); err != nil {
		return out, false, err
	} else if ok {
		out, err = c.replay(rec)
		return out, true, err
	}
	var prior views.IdempotencyRecord
	var refused error
	err = d.UoW.Do(ctx, func(ctx context.Context) error {
		found, err := c.claim(ctx, &prior)
		if err != nil || found {
			return orStored(err, found)
		}
		res, err := fn(ctx)
		if err != nil {
			if class, typed := replayOf(err); typed && class == replayFinal {
				refused = err
				return errRefused
			}
			return err // rolled back, never stored: a RETRYABLE refusal or a failure
		}
		out = res
		return c.save(ctx, storedOK, res)
	})
	switch {
	case err == nil:
		return out, false, nil
	case errors.Is(err, errReplayStored):
		out, err = c.replay(prior)
		return out, true, err
	case errors.Is(err, errRefused):
		return out, false, c.storeRefusal(ctx, refused)
	}
	return out, false, err
}

type keyedCall[Out any] struct {
	d   IdempotencyDeps
	now func() time.Time
	key string
	fp  string
}

// claim takes the key's lock and reports whether an answer is already stored (it
// is then left in prior).
func (c *keyedCall[Out]) claim(ctx context.Context, prior *views.IdempotencyRecord) (bool, error) {
	if err := c.d.Locks.Lock(ctx, lockName(c.key)); err != nil {
		return false, err
	}
	rec, ok, err := c.d.Store.Lookup(ctx, c.key)
	if err != nil || !ok {
		return false, err
	}
	*prior = rec
	return true, nil
}

func orStored(err error, found bool) error {
	if err != nil {
		return err
	}
	if found {
		return errReplayStored
	}
	return nil
}

func (c *keyedCall[Out]) save(ctx context.Context, status int, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("store the answer of key %q: %w", c.key, err)
	}
	return c.d.Store.Save(ctx, views.IdempotencyRecord{
		Key: c.key, Fingerprint: c.fp, Status: status, ContentType: "application/json", Body: raw, CreatedAt: c.now().UTC(),
	})
}

// storeRefusal keeps the refusal under the key after the skill's writes were
// rolled back; a concurrent call that stored an answer first wins. It returns the
// error the agent sees.
func (c *keyedCall[Out]) storeRefusal(ctx context.Context, refused error) error {
	i, _ := entryFor(refused) // a FINAL class came from the catalogue
	e := errorCatalogue[i]
	var prior views.IdempotencyRecord
	err := c.d.UoW.Do(ctx, func(ctx context.Context) error {
		found, err := c.claim(ctx, &prior)
		if err != nil || found {
			return orStored(err, found)
		}
		return c.save(ctx, e.status, storedRefusal{Slug: e.slug, Detail: refused.Error()})
	})
	switch {
	case err == nil:
		return refused
	case errors.Is(err, errReplayStored):
		_, err = c.replay(prior)
		return err
	}
	return err
}

// replay answers a call whose key already has a stored answer: that answer when
// the fingerprint matches, idempotency-key-reused when it does not.
func (c *keyedCall[Out]) replay(rec views.IdempotencyRecord) (out Out, err error) {
	if rec.Fingerprint != c.fp {
		return out, errKeyReused
	}
	if rec.Status != storedOK {
		var r storedRefusal
		if err := json.Unmarshal(rec.Body, &r); err != nil {
			return out, fmt.Errorf("replay the refusal stored under key %q: %w", c.key, err)
		}
		return out, &refusal{status: rec.Status, slug: r.Slug, detail: r.Detail}
	}
	if err := json.Unmarshal(rec.Body, &out); err != nil {
		return out, fmt.Errorf("replay the answer stored under key %q: %w", c.key, err)
	}
	return out, nil
}
