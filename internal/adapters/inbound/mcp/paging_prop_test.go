package mcp

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
)

// TestCursorRoundTripProp: decodeCursor(encodeCursor(k)) is k (the instant normalised to UTC) for
// every key with a non-empty id; the empty cursor is the first page.
func TestCursorRoundTripProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		at := time.Unix(rapid.Int64Range(0, 4e9).Draw(rt, "sec"), rapid.Int64Range(0, 999999999).Draw(rt, "nsec")).UTC()
		k := views.Key{At: at, ID: rapid.StringN(1, -1, -1).Draw(rt, "id")}
		got, err := decodeCursor(encodeCursor(k))
		if err != nil || got == nil || !got.At.Equal(k.At) || got.ID != k.ID {
			rt.Fatalf("decodeCursor(encodeCursor(%+v)) = %+v, %v", k, got, err)
		}
	})
	if k, err := decodeCursor(""); k != nil || err != nil {
		t.Fatalf("the empty cursor is the first page, got %+v, %v", k, err)
	}
}

// TestPageParamsProp: 0 means the default, 1..MaxPageSize is kept, everything else is refused with
// errInvalidLimit; a refused cursor is errInvalidCursor and never a partial answer.
func TestPageParamsProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		limit := rapid.OneOf(rapid.IntRange(-50, usecases.MaxPageSize+50),
			rapid.SampledFrom([]int{-1, 0, 1, usecases.MaxPageSize - 1, usecases.MaxPageSize, usecases.MaxPageSize + 1})).Draw(rt, "limit")
		got, after, err := pageParams(limit, "")
		switch {
		case limit < 0 || limit > usecases.MaxPageSize:
			if err != errInvalidLimit {
				rt.Fatalf("limit %d: err %v", limit, err)
			}
		case limit == 0:
			if err != nil || got != usecases.DefaultPageSize || after != nil {
				rt.Fatalf("limit 0: %d, %v, %v", got, after, err)
			}
		default:
			if err != nil || got != limit || after != nil {
				rt.Fatalf("limit %d: %d, %v, %v", limit, got, after, err)
			}
		}
		cursor := rapid.String().Draw(rt, "cursor")
		if _, key, err := pageParams(1, cursor); err != nil && (err != errInvalidCursor || key != nil) {
			rt.Fatalf("cursor %q: %v, %v", cursor, key, err)
		}
	})
}

// FuzzDecodeCursor: never panics; an accepted cursor has a non-empty id and re-encodes to a
// cursor that decodes to the same key.
func FuzzDecodeCursor(f *testing.F) {
	f.Add("")
	f.Add(encodeCursor(views.Key{At: time.Date(2026, 11, 5, 14, 0, 0, 0, time.UTC), ID: "trl-1"}))
	f.Add(base64.RawURLEncoding.EncodeToString([]byte(`{"s":"2026-11-05T14:00:00Z","i":""}`)))
	f.Add("%%%")
	f.Fuzz(func(t *testing.T, s string) {
		k, err := decodeCursor(s)
		if err != nil {
			if err != errInvalidCursor || k != nil {
				t.Fatalf("decodeCursor(%q) = %v, %v", s, k, err)
			}
			return
		}
		if s == "" {
			if k != nil {
				t.Fatal("empty cursor must be the first page")
			}
			return
		}
		if k == nil || k.ID == "" {
			t.Fatalf("accepted cursor %q without an id: %+v", s, k)
		}
		back, err := decodeCursor(encodeCursor(*k))
		if err != nil || back == nil || !back.At.Equal(k.At) || back.ID != k.ID || strings.TrimSpace(back.ID) != strings.TrimSpace(k.ID) {
			t.Fatalf("re-encoding %+v: %+v, %v", k, back, err)
		}
	})
}

// TestFingerprintProp: the fingerprint ignores the idempotency key and the attribution, depends on
// the tool and on every business argument, and is stable.
func TestFingerprintProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		in := cancelMoveInput{MoveID: rapid.String().Draw(rt, "move"), Reason: rapid.String().Draw(rt, "reason")}
		base, err := fingerprint("cancel_move", in)
		if err != nil {
			rt.Fatal(err)
		}
		other := in
		other.IdempotencyKey = rapid.String().Draw(rt, "key")
		other.ProposalID, other.ApprovedBy, other.AgentID = rapid.String().Draw(rt, "p"), rapid.String().Draw(rt, "a"), rapid.String().Draw(rt, "g")
		if got, _ := fingerprint("cancel_move", other); got != base {
			rt.Fatalf("attribution changed the fingerprint of %+v", in)
		}
		changed := in
		changed.MoveID += "x"
		if got, _ := fingerprint("cancel_move", changed); got == base {
			rt.Fatalf("a different move kept the fingerprint")
		}
		changed = in
		changed.Reason += "x"
		if got, _ := fingerprint("cancel_move", changed); got == base {
			rt.Fatalf("a different reason kept the fingerprint")
		}
		if got, _ := fingerprint("other_tool", in); got == base {
			rt.Fatalf("a different tool kept the fingerprint")
		}
	})
}
