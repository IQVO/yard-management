package repocontract

import (
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/domain/trailer"
)

// trailerDisplaced: ListDisplaced returns the flagged trailers by id after the
// cursor, a marker round trips, and leaving the place takes it off the list.
func trailerDisplaced(t *testing.T, s Store) {
	ids := func(after string, limit int) []string {
		t.Helper()
		page, err := s.Trailers.ListDisplaced(bg, after, limit)
		must(t, err)
		out := []string{}
		for _, tr := range page {
			out = append(out, tr.ID())
		}
		return out
	}
	for i, id := range []string{"trl-3", "trl-1", "trl-2"} {
		tr := Arrived(t, id, "WH1", "T"+id, 0)
		must(t, s.Trailers.Save(bg, tr))
		ArriveAt(t, tr, spot("WH1-P"+id), time.Minute)
		must(t, s.Trailers.Save(bg, tr))
		if i < 2 {
			if ok, err := tr.FlagDisplacement(trailer.SlotRetired, "no free compatible spot", T0.Add(2*time.Minute)); err != nil || !ok {
				t.Fatalf("flag %s: %v %v", id, ok, err)
			}
			must(t, s.Trailers.Save(bg, tr))
		}
	}
	if got := ids("", 10); !reflect.DeepEqual(got, []string{"trl-1", "trl-3"}) {
		t.Fatalf("flagged = %v", got)
	}
	if got := ids("trl-1", 1); !reflect.DeepEqual(got, []string{"trl-3"}) {
		t.Fatalf("after trl-1 = %v", got)
	}
	tr, err := s.Trailers.FindByID(bg, "trl-1")
	must(t, err)
	if when, from := tr.DisplacementFlaggedAt(); !when.Equal(T0.Add(2*time.Minute)) || from != "WH1-Ptrl-1" {
		t.Fatalf("marker round trip: %v %q", when, from)
	}
	must(t, tr.StartMoving(T0.Add(3*time.Minute)))
	must(t, s.Trailers.Save(bg, tr))
	if got := ids("", 10); !reflect.DeepEqual(got, []string{"trl-3"}) {
		t.Fatalf("a trailer that left is not listed: %v", got)
	}
}
