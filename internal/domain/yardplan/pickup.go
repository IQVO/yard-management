package yardplan

import (
	"cmp"
	"slices"
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// StepKind is one kind of preparation step of a pickup.
type StepKind string

// The step kinds, in the order a pickup is prepared.
const (
	StepInspection StepKind = "INSPECTION"
	StepSealCheck  StepKind = "SEAL_CHECK"
	StepMoveToDoor StepKind = "MOVE_TO_DOOR"
)

// DurationSource says where a step's minutes come from.
type DurationSource string

// The duration sources. The only duration the yard policy carries is the hostler
// lease, the time a hostler has to complete one move: it is the allowance of the
// move step. Neither an inspection nor a seal check has a duration anywhere in the
// model, so those two use the fixed planning allowances below (ADR 0021).
const (
	SourcePolicyLease       DurationSource = "POLICY_LEASE"
	SourcePlanningAllowance DurationSource = "PLANNING_ALLOWANCE"
)

// The planning allowances, in minutes, of the steps that have no duration in the
// policy: one required inspection, one seal check.
const (
	InspectionAllowanceMinutes = 15
	SealCheckAllowanceMinutes  = 5
)

// Blocker is a reason the pickup cannot be prepared as asked; any blocker makes
// the plan escalate to a person.
type Blocker string

// The blockers.
const (
	// BlockerUnknownAppointment: the appointment reference is not in the local copy.
	BlockerUnknownAppointment Blocker = "UNKNOWN_APPOINTMENT"
	// BlockerNoTrailerForAppointment: no trailer on site came for the appointment.
	BlockerNoTrailerForAppointment Blocker = "NO_TRAILER_FOR_APPOINTMENT"
	// BlockerTrailerNotOnSite: the chosen trailer has already departed.
	BlockerTrailerNotOnSite Blocker = "TRAILER_NOT_ON_SITE"
	// BlockerTrailerOnHold: the chosen trailer is on hold.
	BlockerTrailerOnHold Blocker = "TRAILER_ON_HOLD"
	// BlockerTrailerHasOpenMove: the chosen trailer already has an open move.
	BlockerTrailerHasOpenMove Blocker = "TRAILER_HAS_OPEN_MOVE"
	// BlockerNoDoorAvailable: no door the trailer may take is free.
	BlockerNoDoorAvailable Blocker = "NO_DOOR_AVAILABLE"
	// BlockerInsufficientTime: the steps, sequenced backward from the pickup, start
	// before now.
	BlockerInsufficientTime Blocker = "INSUFFICIENT_TIME"
)

// PendingInspection is a required inspection the trailer has not passed yet.
type PendingInspection struct {
	Gate       shared.Gate
	TemplateID string
}

// TrailerFacts are what the plan reads of the chosen trailer and the policy.
type TrailerFacts struct {
	// Docked: the trailer is already at a door, so it needs no move and has
	// already passed the pre-dock inspection.
	Docked bool
	// Loaded: the trailer holds goods, so its seal is checked.
	Loaded       bool
	SealRecorded bool
	// Pending are the required inspections not yet passed.
	Pending []PendingInspection
	// LeaseSeconds is the policy's hostler lease: the allowance of the move.
	LeaseSeconds int
}

// Need is one step still to do, before it is placed in time.
type Need struct {
	Kind    StepKind
	Minutes int
	Source  DurationSource
	// Gate and TemplateID name the inspection of an INSPECTION step.
	Gate       shared.Gate
	TemplateID string
	// SealRecorded and Detail describe a SEAL_CHECK step.
	SealRecorded bool
	Detail       string
}

// PlanNeeds lists the steps of a pickup still to do, in the order they are done:
// the pending inspections (by gate: pre-dock, pre-load, pre-departure; then
// template id), the seal check of a loaded trailer, the move to a door. What is
// already done is left out.
func PlanNeeds(f TrailerFacts) []Need {
	out := []Need{}
	pending := slices.Clone(f.Pending)
	slices.SortFunc(pending, func(a, b PendingInspection) int {
		return cmp.Or(cmp.Compare(gateRank(a.Gate), gateRank(b.Gate)), cmp.Compare(a.TemplateID, b.TemplateID))
	})
	for _, p := range pending {
		if f.Docked && p.Gate == shared.GatePreDock {
			continue
		}
		out = append(out, Need{
			Kind: StepInspection, Minutes: InspectionAllowanceMinutes, Source: SourcePlanningAllowance, Gate: p.Gate, TemplateID: p.TemplateID,
			Detail: "pass the " + string(p.Gate) + " inspection of template " + p.TemplateID,
		})
	}
	if f.Loaded {
		detail := "record the seal: none is recorded"
		if f.SealRecorded {
			detail = "check the recorded seal against the load"
		}
		out = append(out, Need{Kind: StepSealCheck, Minutes: SealCheckAllowanceMinutes, Source: SourcePlanningAllowance, SealRecorded: f.SealRecorded, Detail: detail})
	}
	if !f.Docked {
		out = append(out, Need{Kind: StepMoveToDoor, Minutes: moveMinutes(f.LeaseSeconds), Source: SourcePolicyLease, Detail: "move the trailer to its door"})
	}
	return out
}

// moveMinutes is the hostler lease in whole minutes, rounded up, at least one.
func moveMinutes(leaseSeconds int) int {
	return max((leaseSeconds+59)/60, 1)
}

func gateRank(g shared.Gate) int {
	switch g {
	case shared.GatePreDock:
		return 0
	case shared.GatePreLoad:
		return 1
	case shared.GatePreDeparture:
		return 2
	}
	return 3
}

// Step is a need placed in time.
type Step struct {
	Need
	Sequence int
	// StartBy is the latest instant the step may start so the pickup is met;
	// FinishBy is when it must be done (the start of the next step, or the pickup).
	StartBy  time.Time
	FinishBy time.Time
}

// PlanInput is everything BuildPickupPlan reads.
type PlanInput struct {
	Now      time.Time
	PickupAt time.Time
	Needs    []Need
	Blockers []Blocker
}

// Plan is a pickup preparation plan: advice a person executes through the L3
// tools; it changes nothing.
type Plan struct {
	Steps []Step
	// RequiredMinutes is the sum of the steps; AvailableMinutes the whole minutes
	// from now to the pickup.
	RequiredMinutes  int64
	AvailableMinutes int64
	// SlackMinutes is how many whole minutes before the first step must start (0
	// when it does not fit); ShortfallMinutes how many minutes too late the first
	// step already is, rounded up (0 when it fits).
	SlackMinutes     int64
	ShortfallMinutes int64
	// Escalate is true when a person must decide: any blocker, or no sequence
	// fits. Reasons lists them: blockers sorted by code, INSUFFICIENT_TIME last.
	Escalate bool
	Reasons  []Blocker
}

// BuildPickupPlan places the needs in time backward from the pickup: the last
// step finishes at the pickup, each earlier one finishes when the next starts. The
// plan escalates when a blocker is given or when the first step would have to start
// before now (YF-36).
func BuildPickupPlan(in PlanInput) Plan {
	p := Plan{Steps: make([]Step, len(in.Needs)), Reasons: []Blocker{}}
	cursor := in.PickupAt.UTC()
	for i := len(in.Needs) - 1; i >= 0; i-- {
		n := in.Needs[i]
		start := cursor.Add(-time.Duration(n.Minutes) * time.Minute)
		p.Steps[i] = Step{Need: n, Sequence: i + 1, StartBy: start, FinishBy: cursor}
		p.RequiredMinutes += int64(n.Minutes)
		cursor = start
	}
	p.AvailableMinutes = max(int64(in.PickupAt.Sub(in.Now)/time.Minute), 0)
	if late := in.Now.Sub(cursor); cursor.Before(in.Now) {
		p.ShortfallMinutes = int64((late + time.Minute - 1) / time.Minute)
	} else {
		p.SlackMinutes = int64(-late / time.Minute)
	}
	p.Reasons = sortedBlockers(in.Blockers)
	if p.ShortfallMinutes > 0 {
		p.Reasons = append(p.Reasons, BlockerInsufficientTime)
	}
	p.Escalate = len(p.Reasons) > 0
	return p
}

// sortedBlockers returns the blockers once each, by code.
func sortedBlockers(in []Blocker) []Blocker {
	out := slices.Clone(in)
	slices.Sort(out)
	out = slices.Compact(out)
	if out == nil {
		out = []Blocker{}
	}
	return out
}
