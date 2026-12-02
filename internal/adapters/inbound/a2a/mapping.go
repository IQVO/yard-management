package a2a

import (
	"fmt"
	"time"

	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
)

// locationDTO is a spot or door by code.
type locationDTO struct {
	Kind string `json:"kind"`
	Code string `json:"code"`
}

func locationOf(l *shared.Location) *locationDTO {
	if l == nil {
		return nil
	}
	return &locationDTO{Kind: string(l.Kind), Code: l.Code}
}

type sealDTO struct {
	State  string  `json:"state"`
	Number *string `json:"number"`
	Class  *string `json:"class"`
}

// trailerDTO is a trailer as an agent reads it: where it is, what state it is
// in and how long it has been on site. Domain types never cross the boundary.
type trailerDTO struct {
	TrailerID     string       `json:"trailerId"`
	SiteID        string       `json:"siteId"`
	UnitNumber    string       `json:"unitNumber"`
	CarrierSCAC   *string      `json:"carrierScac"`
	Kind          string       `json:"kind"`
	LoadState     string       `json:"loadState"`
	State         string       `json:"state"`
	Location      *locationDTO `json:"location"`
	DoorWork      *string      `json:"doorWork"`
	Secured       bool         `json:"secured"`
	Seal          sealDTO      `json:"seal"`
	Hold          *string      `json:"hold"`
	VisitID       *string      `json:"visitId"`
	AppointmentID *string      `json:"appointmentId"`
	OpenMoveID    *string      `json:"openMoveId"`
	ArrivedAt     string       `json:"arrivedAt"`
	DepartedAt    *string      `json:"departedAt"`
	// DwellMinutes counts whole minutes from arrival to departure, or to the
	// answer's asOf while the trailer is still on site.
	DwellMinutes int `json:"dwellMinutes"`
}

func trailerDTOs(ts []views.Trailer, now time.Time) []trailerDTO {
	out := make([]trailerDTO, 0, len(ts))
	for _, t := range ts {
		out = append(out, toTrailerDTO(t, now))
	}
	return out
}

func toTrailerDTO(t views.Trailer, now time.Time) trailerDTO {
	dto := trailerDTO{
		TrailerID: t.TrailerID, SiteID: t.SiteID, UnitNumber: t.UnitNumber, CarrierSCAC: t.CarrierSCAC,
		Kind: string(t.Kind), LoadState: string(t.LoadState), State: t.State, Location: locationOf(t.Location),
		DoorWork: t.DoorWork, Secured: t.SecuredAt != nil,
		Seal: sealDTO{State: t.Seal.State, Number: t.Seal.Number, Class: t.Seal.Class},
		Hold: t.Hold, VisitID: t.VisitID, AppointmentID: t.AppointmentID, OpenMoveID: t.OpenMoveID,
		ArrivedAt: stamp(t.ArrivedAt),
	}
	end := now
	if t.DepartedAt != nil {
		s := stamp(*t.DepartedAt)
		dto.DepartedAt = &s
		end = t.DepartedAt.UTC()
	}
	dto.DwellMinutes = minutesBetween(t.ArrivedAt, end)
	return dto
}

// minutesBetween is the whole minutes from a to b, never negative.
func minutesBetween(a, b time.Time) int {
	if !b.After(a) {
		return 0
	}
	return int(b.Sub(a) / time.Minute)
}

func (t trailerDTO) summary() string {
	where := "in motion"
	if t.Location != nil {
		where = fmt.Sprintf("at %s %s", t.Location.Kind, t.Location.Code)
	}
	line := fmt.Sprintf("%s (%s) %s on %s, %d min on site", t.UnitNumber, t.State, where, t.SiteID, t.DwellMinutes)
	if t.Hold != nil {
		line += ", on hold " + *t.Hold
	}
	return line
}

// moveDTO is the move request an agent gets back.
type moveDTO struct {
	MoveID       string       `json:"moveId"`
	SiteID       string       `json:"siteId"`
	TrailerID    string       `json:"trailerId"`
	Performer    string       `json:"performer"`
	From         *locationDTO `json:"from"`
	To           locationDTO  `json:"to"`
	Reason       string       `json:"reason"`
	PriorityBand int          `json:"priorityBand"`
	DueBy        *string      `json:"dueBy"`
	State        string       `json:"state"`
	RequestedAt  string       `json:"requestedAt"`
}

func toMoveDTO(m views.Move) moveDTO {
	dto := moveDTO{
		MoveID: m.MoveID, SiteID: m.SiteID, TrailerID: m.TrailerID, Performer: m.Performer, From: locationOf(m.From),
		To: locationDTO{Kind: string(m.To.Kind), Code: m.To.Code}, Reason: m.Reason, PriorityBand: m.Priority.Band,
		State: m.State, RequestedAt: stamp(m.RequestedAt),
	}
	if m.Priority.DueBy != nil {
		s := stamp(*m.Priority.DueBy)
		dto.DueBy = &s
	}
	return dto
}

func (m moveDTO) summary(replayed bool) string {
	line := fmt.Sprintf("move %s %s: trailer %s to %s %s (%s, band %d)", m.MoveID, m.State, m.TrailerID, m.To.Kind, m.To.Code, m.Reason, m.PriorityBand)
	if replayed {
		line += "; replay of the first call with this idempotencyKey"
	}
	return line
}
