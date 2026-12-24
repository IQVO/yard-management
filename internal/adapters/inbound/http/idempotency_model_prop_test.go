package http_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"testing"

	"pgregory.net/rapid"
)

// ikCall is one keyed request the model remembers with its first answer.
type ikCall struct {
	key, path string
	body      []byte
	code      int
	answer    []byte
}

// ikHarness drives the real router, the real Idempotency-Key middleware and the real use cases
// over the in-memory store. Its model is the set of keys already answered with a 2xx: the same
// key and request must replay that answer byte for byte, marked Idempotency-Replayed, and
// publish nothing; the same key with another request is 409 idempotency-key-reused and
// publishes nothing; a missing or malformed key is refused before anything runs.
type ikHarness struct {
	g      *rig
	cov    map[string]int
	stored []ikCall
	moves  []string
	seq    int
}

func (h *ikHarness) events() int { return len(h.g.env.Store.Events()) }

func (h *ikHarness) send(path string, body []byte, key string) reply {
	if key == "" {
		return h.g.do(http.MethodPost, path, body)
	}
	return h.g.do(http.MethodPost, path, body, "Idempotency-Key", key)
}

func (h *ikHarness) keyed(t *rapid.T, label, path string, body []byte) reply {
	h.seq++
	key := fmt.Sprintf("ik-%d", h.seq)
	before := h.events()
	got := h.send(path, body, key)
	if got.Header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("%s: a first request under a fresh key is marked replayed", label)
	}
	if got.Code >= 200 && got.Code < 300 {
		h.cov[label]++
		h.stored = append(h.stored, ikCall{key: key, path: path, body: body, code: got.Code, answer: got.Body})
		if h.events() == before {
			t.Fatalf("%s accepted (%d) but published nothing", label, got.Code)
		}
	} else {
		h.cov[label+"-refused"]++
		if h.events() != before {
			t.Fatalf("%s refused (%d %s) but published %d events", label, got.Code, got.Body, h.events()-before)
		}
	}
	return got
}

// CheckIn is a DROP walk-in under a fresh key.
func (h *ikHarness) CheckIn(t *rapid.T) {
	plate := rapid.SampledFrom([]string{"P1", "P2", "P3", "P4"}).Draw(t, "plate")
	unit := rapid.SampledFrom([]string{"U1", "U2", "U3", "U4"}).Draw(t, "unit")
	body, _ := json.Marshal(map[string]any{
		"siteId": "WH1", "carrier": "Acme Freight", "carrierScac": "ACME", "tractorPlate": plate, "purpose": "DROP",
		"trailers": []map[string]any{{"unitNumber": unit, "kind": "DRY_VAN", "loadState": "LOADED"}},
	})
	got := h.keyed(t, "checkIn", "/visits", body)
	if got.Code == http.StatusCreated {
		moves, _ := got.JSON()["moves"].([]any)
		for _, m := range moves {
			h.moves = append(h.moves, m.(map[string]any)["moveId"].(string))
		}
	}
}

// Complete finishes one of the visiting drivers' moves under a fresh key.
func (h *ikHarness) Complete(t *rapid.T) {
	if len(h.moves) == 0 {
		t.Skip("no move yet")
	}
	id := rapid.SampledFrom(h.moves).Draw(t, "move")
	h.keyed(t, "complete", "/moves/"+id+"/completions", nil)
}

// Replay sends an answered request again under its key.
func (h *ikHarness) Replay(t *rapid.T) {
	if len(h.stored) == 0 {
		t.Skip("nothing answered yet")
	}
	c := rapid.SampledFrom(h.stored).Draw(t, "call")
	before := h.events()
	got := h.send(c.path, c.body, c.key)
	h.cov["replay"]++
	if got.Code != c.code || !bytes.Equal(got.Body, c.answer) || got.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay of %s %s: %d %s (replayed %q), want %d %s replayed", c.key, c.path, got.Code, got.Body, got.Header.Get("Idempotency-Replayed"), c.code, c.answer)
	}
	if h.events() != before {
		t.Fatalf("replay of %s published %d events", c.key, h.events()-before)
	}
}

// Reuse sends another request under an answered key.
func (h *ikHarness) Reuse(t *rapid.T) {
	if len(h.stored) == 0 {
		t.Skip("nothing answered yet")
	}
	c := rapid.SampledFrom(h.stored).Draw(t, "call")
	body := []byte(`{"siteId":"WH1","carrier":"Other","tractorPlate":"PX","purpose":"BOBTAIL"}`)
	path := "/visits"
	if rapid.Bool().Draw(t, "otherPath") || bytes.Equal(c.body, body) {
		path = c.path + "x"
	}
	before := h.events()
	got := h.send(path, body, c.key)
	h.cov["reuse"]++
	if path == "/visits" && (got.Code != http.StatusConflict || got.Slug() != "idempotency-key-reused") {
		t.Fatalf("key %s reused with another body: %d %s, want 409 idempotency-key-reused", c.key, got.Code, got.Body)
	}
	if got.Code < 400 || h.events() != before {
		t.Fatalf("key %s reused on %s: %d and %d events, want a refusal that publishes nothing", c.key, path, got.Code, h.events()-before)
	}
}

// BadKey sends a check-in with no key or a malformed one.
func (h *ikHarness) BadKey(t *rapid.T) {
	key := rapid.SampledFrom([]string{"", "bad\x01key", string(bytes.Repeat([]byte("k"), 129))}).Draw(t, "key")
	before := h.events()
	got := h.send("/visits", []byte(`{"siteId":"WH1","carrier":"Acme","tractorPlate":"PB","purpose":"BOBTAIL"}`), key)
	h.cov["bad-key"]++
	want := "idempotency-key-required"
	if key != "" {
		want = "idempotency-key-invalid"
	}
	if got.Code != http.StatusBadRequest || got.Slug() != want || h.events() != before {
		t.Fatalf("key %q: %d %s with %d events, want 400 %s and nothing published", key, got.Code, got.Body, h.events()-before, want)
	}
}

func runIdempotencyModel(t *testing.T, cov map[string]int) {
	rapid.Check(t, func(rt *rapid.T) {
		g := newRig(t)
		g.seedSite()
		h := &ikHarness{g: g, cov: map[string]int{}}
		rt.Repeat(map[string]func(*rapid.T){
			"checkIn": h.CheckIn, "complete": h.Complete, "replay": h.Replay, "reuse": h.Reuse, "badKey": h.BadKey,
		})
		for k, n := range h.cov {
			cov[k] += n
		}
	})
}

// TestIdempotencyKeyModelProp: random keyed check-ins and move completions, replays of answered
// keys, reused keys and missing or malformed keys over the real REST adapter agree with the
// model of answered keys: a replay is the first answer byte for byte and publishes nothing.
func TestIdempotencyKeyModelProp(t *testing.T) { runIdempotencyModel(t, map[string]int{}) }

// TestIdempotencyKeyModelPropCoverage: every action and outcome is reached.
func TestIdempotencyKeyModelPropCoverage(t *testing.T) {
	cov := map[string]int{}
	runIdempotencyModel(t, cov)
	var missing []string
	for _, o := range []string{"checkIn", "checkIn-refused", "complete", "complete-refused", "replay", "reuse", "bad-key"} {
		if cov[o] == 0 {
			missing = append(missing, o)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("never reached %v: %v", missing, cov)
	}
}
