package usecases

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/inspection"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
	"github.com/claudioed/yard-management/internal/domain/yardpolicy"
)

// --- YF-36: pickup preparation plan --------------------------------------------

// PickupPlanInput names the pickup: exactly one of AppointmentID and TrailerID, and
// the instant the carrier is due.
type PickupPlanInput struct {
	AppointmentID string
	TrailerID     string
	PickupAt      time.Time
}

// ProposePickupPlan chooses the trailer of a pickup and lists the steps that prepare it
// (YF-36): the inspections the site policy still requires, the seal check, the move to a
// door, each timed backward from the pickup. The plan escalates when a person must decide:
// no trailer, a held or already moving or departed trailer, no door, or no sequence that
// fits before the pickup. It is advice: the person carries each step out through the L3
// tool it names (open_inspection, record_seal, request_move); nothing is written here.
func (y *Yard) ProposePickupPlan(ctx context.Context, in PickupPlanInput) (views.PickupPlan, error) {
	now := y.now()
	appointmentID, trailerID := strings.TrimSpace(in.AppointmentID), strings.TrimSpace(in.TrailerID)
	switch {
	case (appointmentID == "") == (trailerID == ""):
		return views.PickupPlan{}, shared.Invalid("give exactly one of appointmentId and trailerId")
	case in.PickupAt.IsZero() || !in.PickupAt.After(now):
		return views.PickupPlan{}, shared.Invalid("pickupAt must be an instant after now")
	}
	pickup := in.PickupAt.UTC()
	out := views.PickupPlan{AsOf: now, PickupAt: pickup, AppointmentID: ptr(appointmentID), Steps: []views.PickupStep{}, EscalationReasons: []string{}}

	tr, appt, blockers, err := y.pickupTrailer(ctx, appointmentID, trailerID)
	if err != nil {
		return views.PickupPlan{}, err
	}
	if appt != nil {
		out.SiteID = ptr(appt.SiteID)
	}
	var needs []yardplan.Need
	if tr != nil {
		out.SiteID = ptr(tr.SiteID())
		var door string
		needs, door, blockers, err = y.pickupNeeds(ctx, tr, appt, pickup, blockers)
		if err != nil {
			return views.PickupPlan{}, err
		}
		s := tr.Snapshot()
		out.Trailer = &views.PickupTrailer{TrailerID: s.ID, UnitNumber: s.Number, Kind: s.Kind, State: string(s.State), Location: s.Location.Ptr(), LoadState: s.LoadState, Hold: ptr(string(s.Hold))}
		out.DoorCode = ptr(door)
	}
	plan := yardplan.BuildPickupPlan(yardplan.PlanInput{Now: now, PickupAt: pickup, Needs: needs, Blockers: blockers})
	out.Steps = make([]views.PickupStep, 0, len(plan.Steps))
	for _, st := range plan.Steps {
		out.Steps = append(out.Steps, pickupStepView(st, out.Trailer, out.DoorCode, pickup))
	}
	out.RequiredMinutes, out.AvailableMinutes, out.SlackMinutes, out.ShortfallMinutes = plan.RequiredMinutes, plan.AvailableMinutes, plan.SlackMinutes, plan.ShortfallMinutes
	out.Escalate = plan.Escalate
	for _, r := range plan.Reasons {
		out.EscalationReasons = append(out.EscalationReasons, string(r))
	}
	return out, nil
}

// pickupTrailer chooses the trailer: the one named, or the one that came for the
// appointment. No trailer is a blocker, not an error, except an explicit trailer id the
// yard has never seen (ErrTrailerNotFound).
func (y *Yard) pickupTrailer(ctx context.Context, appointmentID, trailerID string) (*trailer.Trailer, *views.Appointment, []yardplan.Blocker, error) {
	if trailerID != "" {
		tr, err := y.loadTrailer(ctx, trailerID)
		return tr, nil, nil, err
	}
	appt, ok, err := y.d.Appointments.Get(ctx, appointmentID)
	if err != nil {
		return nil, nil, nil, err
	}
	if !ok {
		return nil, nil, []yardplan.Blocker{yardplan.BlockerUnknownAppointment}, nil
	}
	tr, err := y.d.Trailers.FindByAppointment(ctx, appointmentID)
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return nil, &appt, []yardplan.Blocker{yardplan.BlockerNoTrailerForAppointment}, nil
	case err != nil:
		return nil, nil, nil, err
	}
	return tr, &appt, nil, nil
}

// pickupNeeds reads what the chosen trailer still needs and the blockers it raises.
func (y *Yard) pickupNeeds(ctx context.Context, tr *trailer.Trailer, appt *views.Appointment, pickup time.Time, blockers []yardplan.Blocker) ([]yardplan.Need, string, []yardplan.Blocker, error) {
	s := tr.Snapshot()
	if s.State == trailer.Departed {
		return nil, "", append(blockers, yardplan.BlockerTrailerNotOnSite), nil
	}
	if s.Hold != "" {
		blockers = append(blockers, yardplan.BlockerTrailerOnHold)
	}
	open, err := y.openMoveID(ctx, s.ID)
	if err != nil {
		return nil, "", nil, err
	}
	if open != "" {
		blockers = append(blockers, yardplan.BlockerTrailerHasOpenMove)
	}
	pol, err := y.policyOf(ctx, s.SiteID)
	if err != nil {
		return nil, "", nil, err
	}
	pending, err := y.pendingInspections(ctx, tr, pol)
	if err != nil {
		return nil, "", nil, err
	}
	docked := s.State == trailer.Docked
	door := ""
	switch {
	case docked:
		door = s.Location.Code
	case s.Hold == "" && open == "":
		if door, err = y.pickupDoor(ctx, tr, appt, pickup); err != nil {
			return nil, "", nil, err
		}
		if door == "" {
			blockers = append(blockers, yardplan.BlockerNoDoorAvailable)
		}
	}
	needs := yardplan.PlanNeeds(yardplan.TrailerFacts{
		Docked: docked, Loaded: s.LoadState != shared.LoadEmpty, SealRecorded: s.SealNumber != "", Pending: pending,
		LeaseSeconds: int(pol.Lease() / time.Second),
	})
	return needs, door, blockers, nil
}

// pendingInspections are the inspections the site policy requires before the trailer
// docks and before it leaves, that it has not passed. The load gate is not planned: the
// plan does not sequence the loading itself.
func (y *Yard) pendingInspections(ctx context.Context, tr *trailer.Trailer, pol *yardpolicy.Policy) ([]yardplan.PendingInspection, error) {
	var out []yardplan.PendingInspection
	var records []inspection.Record
	loaded := false
	for _, gate := range []shared.Gate{shared.GatePreDock, shared.GatePreDeparture} {
		rules := pol.InspectionRules(gate, tr.Purpose(), tr.Kind())
		if len(rules) == 0 {
			continue
		}
		if !loaded {
			var err error
			if records, err = y.d.Inspections.Completed(ctx, tr.ID()); err != nil {
				return nil, err
			}
			loaded = true
		}
		for _, r := range rules {
			if inspection.Judge(gate, r.TemplateID, records) != nil {
				out = append(out, yardplan.PendingInspection{Gate: gate, TemplateID: r.TemplateID})
			}
		}
	}
	return out, nil
}

// pickupDoor is the door the plan proposes: the appointment's own door when the trailer
// may take it, else the first free door of the site, by code, that it may take. The
// closure of a door is judged at the pickup time. "" when no door will do.
func (y *Yard) pickupDoor(ctx context.Context, tr *trailer.Trailer, appt *views.Appointment, pickup time.Time) (string, error) {
	var codes []string
	if appt != nil && appt.DoorCode != "" {
		codes = append(codes, appt.DoorCode)
	}
	locs, err := y.d.Locations.ListBySite(ctx, tr.SiteID())
	if err != nil {
		return "", err
	}
	for _, l := range locs {
		if l.Kind == shared.Door && (len(codes) == 0 || l.Code != codes[0]) {
			codes = append(codes, l.Code)
		}
	}
	for _, code := range codes {
		loc := shared.Location{Kind: shared.Door, Code: code}
		ok, err := y.placeable(ctx, tr, loc, pickup)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		_, err = y.d.Moves.FindOpenByDestination(ctx, loc)
		switch {
		case errors.Is(err, ports.ErrNotFound):
			return code, nil
		case err != nil:
			return "", err
		}
	}
	return "", nil
}

// The L3 tools a plan step names (docs/adr/0007, 0015) and the authority they carry.
const (
	toolOpenInspection = "open_inspection"
	toolRecordSeal     = "record_seal"
	toolRequestMove    = "request_move"
	toolAuthority      = "L3"
)

func pickupStepView(st yardplan.Step, tr *views.PickupTrailer, door *string, pickup time.Time) views.PickupStep {
	v := views.PickupStep{
		Sequence: st.Sequence, Kind: string(st.Kind), StartBy: st.StartBy, FinishBy: st.FinishBy, Minutes: st.Minutes,
		DurationSource: string(st.Source), Detail: st.Detail, Authority: toolAuthority, Arguments: map[string]any{},
	}
	if tr == nil {
		return v
	}
	v.Arguments["trailerId"] = tr.TrailerID
	switch st.Kind {
	case yardplan.StepInspection:
		v.Tool = toolOpenInspection
		v.Arguments["templateId"], v.Arguments["gate"] = st.TemplateID, string(st.Gate)
	case yardplan.StepSealCheck:
		v.Tool = toolRecordSeal
		v.Arguments["state"] = "INTACT"
	case yardplan.StepMoveToDoor:
		v.Tool = toolRequestMove
		v.Arguments["reason"] = "TO_DOOR"
		v.Arguments["dueBy"] = pickup.UTC().Format(time.RFC3339)
		if door != nil {
			v.Arguments["to"] = map[string]any{"kind": string(shared.Door), "code": *door}
		}
	}
	return v
}
