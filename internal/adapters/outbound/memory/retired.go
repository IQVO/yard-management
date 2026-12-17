package memory

import (
	"context"
	"sort"

	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/trailer"
)

// RetiredOccupied implements ports.Locations: the decommissioned slots a
// PARKED or DOCKED trailer still stands at, by code after the cursor.
func (l *Locations) RetiredOccupied(_ context.Context, after string, limit int) ([]views.LocationInfo, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	occupied := map[string]bool{}
	for _, t := range l.s.st.trailers {
		if t.State == trailer.Parked || t.State == trailer.Docked {
			occupied[t.Location.Code] = true
		}
	}
	out := []views.LocationInfo{}
	for code, loc := range l.s.st.locations {
		if !loc.Active && code > after && occupied[code] {
			out = append(out, loc)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
