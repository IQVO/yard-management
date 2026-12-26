package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
)

// yardStatusArgs are the arguments of yard_status. Names are camelCase; the
// snake_case names are deliberately not accepted here.
type yardStatusArgs struct {
	TrailerID  string `json:"trailerId"`
	UnitNumber string `json:"unitNumber"`
	SiteID     string `json:"siteId"`
}

// statusTarget says which question a yard_status call asks.
type statusTarget int

const (
	targetTrailer statusTarget = iota + 1
	targetUnit
	targetSite
)

// target resolves which of the three questions the arguments ask: a trailer by
// id, the trailers on site with a unit number (siteId narrows), or a whole site.
// Exactly one of trailerId, unitNumber, siteId leads: an id never combines with
// anything, a unit number only with its site.
func (a yardStatusArgs) target() (statusTarget, *problem) {
	id, unit, site := !blank(a.TrailerID), !blank(a.UnitNumber), !blank(a.SiteID)
	switch {
	case id && (unit || site):
		return 0, problemInvalidArgument("trailerId stands alone: pass trailerId, or unitNumber (with an optional siteId), or siteId")
	case id:
		return targetTrailer, nil
	case unit:
		return targetUnit, nil
	case site:
		return targetSite, nil
	}
	return 0, problemInvalidArgument("one of trailerId, unitNumber or siteId is required")
}

// yardStatus answers "where is this trailer, what is on site, what needs
// attention first" from the three read use cases behind get_trailer,
// list_trailers and get_yard_board. It changes nothing.
func (d Deps) yardStatus(ctx context.Context, raw json.RawMessage) (skillDTO, *problem) {
	var args yardStatusArgs
	if prob := decodeArgs(raw, &args); prob != nil {
		return skillDTO{}, prob
	}
	which, prob := args.target()
	if prob != nil {
		return skillDTO{}, prob
	}
	var out yardStatus
	var err error
	switch which {
	case targetTrailer:
		out, err = d.trailerStatus(ctx, strings.TrimSpace(args.TrailerID))
	case targetUnit:
		out, err = d.unitStatus(ctx, strings.TrimSpace(args.UnitNumber), strings.TrimSpace(args.SiteID))
	default:
		out, err = d.siteStatus(ctx, strings.TrimSpace(args.SiteID))
	}
	if err != nil {
		return skillDTO{}, problemFromError(ctx, err)
	}
	return skillDTO{YardStatus: &out, summary: out.summary()}, nil
}

// trailerStatus is the get_trailer read.
func (d Deps) trailerStatus(ctx context.Context, id string) (yardStatus, error) {
	t, err := d.Yard.GetTrailer(ctx, id)
	if err != nil {
		return yardStatus{}, err
	}
	now := d.Clock.Now().UTC()
	trailers := []views.Trailer{t}
	return yardStatus{Scope: "trailer", AsOf: stamp(now), Trailers: trailerDTOs(trailers, now), Exceptions: rankExceptions(trailers, nil, now)}, nil
}

// unitStatus is the list_trailers read filtered by unit number: the trailers on
// site (not DEPARTED) carrying it. A departed trailer is found by its id.
func (d Deps) unitStatus(ctx context.Context, unit, siteID string) (yardStatus, error) {
	page, err := d.Yard.ListTrailers(ctx, views.TrailerFilter{SiteID: siteID, UnitNumber: unit}, nil, usecases.DefaultPageSize)
	if err != nil {
		return yardStatus{}, err
	}
	if len(page.Items) == 0 {
		return yardStatus{}, fmt.Errorf("no trailer with that unitNumber is on site (a departed trailer is found by its trailerId): %w", usecases.ErrTrailerNotFound)
	}
	now := d.Clock.Now().UTC()
	return yardStatus{Scope: "unit", AsOf: stamp(now), Trailers: trailerDTOs(page.Items, now), Exceptions: rankExceptions(page.Items, nil, now)}, nil
}

// siteStatus is the get_yard_board read: the whole picture of a site and its
// ranked exceptions, measured at the board's own instant.
func (d Deps) siteStatus(ctx context.Context, siteID string) (yardStatus, error) {
	board, err := d.Yard.GetYardBoard(ctx, siteID)
	if err != nil {
		return yardStatus{}, err
	}
	trailers := boardTrailers(board)
	now := board.AsOf.UTC()
	return yardStatus{
		Scope: "site", AsOf: stamp(now),
		Site: &siteDTO{
			SiteID: board.SiteID, TrailersOnSite: len(trailers), InMove: len(board.InMove), OpenMoves: len(board.OpenMoves),
			Spots: occupancy(board.Spots), Doors: occupancy(board.Doors),
		},
		Trailers:   trailerDTOs(trailers, now),
		Exceptions: rankExceptions(trailers, board.OpenMoves, now),
	}, nil
}

// boardTrailers lists every trailer on the board once, by arrival then id: the
// parked and docked ones at their places and the ones in motion.
func boardTrailers(b views.YardBoard) []views.Trailer {
	seen := map[string]bool{}
	var out []views.Trailer
	add := func(t views.Trailer) {
		if !seen[t.TrailerID] {
			seen[t.TrailerID] = true
			out = append(out, t)
		}
	}
	for _, places := range [][]views.BoardPlace{b.Spots, b.Doors} {
		for _, p := range places {
			if p.Trailer != nil {
				add(*p.Trailer)
			}
		}
	}
	for _, t := range b.InMove {
		add(t)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ArrivedAt.Equal(out[j].ArrivedAt) {
			return out[i].ArrivedAt.Before(out[j].ArrivedAt)
		}
		return out[i].TrailerID < out[j].TrailerID
	})
	return out
}

func occupancy(places []views.BoardPlace) occupancyDTO {
	o := occupancyDTO{Total: len(places)}
	for _, p := range places {
		if p.Trailer != nil {
			o.Occupied++
		}
		if p.Closed {
			o.Closed++
		}
	}
	return o
}

// stamp renders an instant the way every answer does.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// yardStatus is the DTO of the yard_status skill.
type yardStatus struct {
	// Scope is trailer (one id), unit (a unit number lookup) or site.
	Scope      string         `json:"scope"`
	AsOf       string         `json:"asOf"`
	Site       *siteDTO       `json:"site,omitempty"`
	Trailers   []trailerDTO   `json:"trailers"`
	Exceptions []exceptionDTO `json:"exceptions"`
}

type siteDTO struct {
	SiteID         string       `json:"siteId"`
	TrailersOnSite int          `json:"trailersOnSite"`
	InMove         int          `json:"inMove"`
	OpenMoves      int          `json:"openMoves"`
	Spots          occupancyDTO `json:"spots"`
	Doors          occupancyDTO `json:"doors"`
}

type occupancyDTO struct {
	Total    int `json:"total"`
	Occupied int `json:"occupied"`
	Closed   int `json:"closed"`
}

// summary is the one-line form of the answer.
func (y yardStatus) summary() string {
	switch y.Scope {
	case "site":
		s := y.Site
		line := fmt.Sprintf("%s: %s on site (%d of %d spots and %d of %d doors occupied), %s, %s",
			s.SiteID, plural(s.TrailersOnSite, "trailer"), s.Spots.Occupied, s.Spots.Total, s.Doors.Occupied, s.Doors.Total,
			plural(s.OpenMoves, "open move"), plural(len(y.Exceptions), "exception"))
		if len(y.Exceptions) > 0 {
			line += "; first: " + y.Exceptions[0].Detail
		}
		return line
	default:
		parts := make([]string, 0, len(y.Trailers))
		for _, t := range y.Trailers {
			parts = append(parts, t.summary())
		}
		return strings.Join(parts, "; ")
	}
}
