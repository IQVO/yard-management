package views

import (
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// The read DTOs of the four agent features of ADR 0021 (YF-35 to YF-38). They are
// answers computed from existing read models: nothing here is stored, and no field
// is an amount of money (minutes only). The JSON tags are the camelCase wire form
// of the MCP tools.

// NextDoorPolicy is the clock the ranking measured against.
type NextDoorPolicy struct {
	// Declared is false for a site that never declared a yard policy.
	Declared bool `json:"declared"`
	// FreeTimeMinutes is the detention free time, null when the policy has none; the
	// ranking then falls back to the dwell threshold of each trailer's kind.
	FreeTimeMinutes *int `json:"freeTimeMinutes"`
}

// FreeDoor is a door that can take a trailer now.
type FreeDoor struct {
	Code     string  `json:"code"`
	DockFlow *string `json:"dockFlow"`
}

// NextDoorRow is one ranked waiting trailer.
type NextDoorRow struct {
	Rank       int                `json:"rank"`
	TrailerID  string             `json:"trailerId"`
	UnitNumber string             `json:"unitNumber"`
	Kind       shared.TrailerKind `json:"kind"`
	State      string             `json:"state"`
	Location   *shared.Location   `json:"location"`
	ArrivedAt  time.Time          `json:"arrivedAt"`
	// DwellMinutes is the time on site so far.
	DwellMinutes int64 `json:"dwellMinutes"`
	// RemainingMinutes is what is left of the free time (or, without one, of the kind's dwell
	// threshold); zero or negative once it ran out; null when the policy has no clock for the trailer.
	RemainingMinutes *int64 `json:"remainingMinutes"`
	// Basis is FREE_TIME, DWELL_THRESHOLD or NONE.
	Basis string `json:"basis"`
	// ReasonCode is FREE_TIME_EXHAUSTED, FREE_TIME_RUNNING, DWELL_THRESHOLD_REACHED, DWELL_THRESHOLD_RUNNING or NO_CLOCK.
	ReasonCode string `json:"reasonCode"`
	// Constraint is HAZMAT or REEFER when the trailer declares a placement constraint, null otherwise.
	Constraint *string `json:"constraint"`
	// EligibleFreeDoors are the free doors the trailer may take now (flow, closure, hold rules of the
	// placement), by code; empty when none.
	EligibleFreeDoors []string `json:"eligibleFreeDoors"`
	// PreDockInspectionPending is true when the site policy asks for a PRE_DOCK inspection the trailer has
	// not passed: a move to a door would be refused until it does.
	PreDockInspectionPending bool   `json:"preDockInspectionPending"`
	Detail                   string `json:"detail"`
}

// NextDoorExcluded is a trailer left out of the ranking, with the reason.
type NextDoorExcluded struct {
	TrailerID  string `json:"trailerId"`
	UnitNumber string `json:"unitNumber"`
	// ReasonCode is ON_HOLD or OPEN_MOVE.
	ReasonCode string `json:"reasonCode"`
	Detail     string `json:"detail"`
}

// NextDoor is the answer of RecommendNextDoor (YF-35): it recommends, and changes nothing.
type NextDoor struct {
	SiteID string         `json:"siteId"`
	AsOf   time.Time      `json:"asOf"`
	Policy NextDoorPolicy `json:"policy"`
	// FreeDoors are the open, empty, unreserved doors now; empty means the ranking is for the next door that frees.
	FreeDoors []FreeDoor         `json:"freeDoors"`
	Ranked    []NextDoorRow      `json:"ranked"`
	Excluded  []NextDoorExcluded `json:"excluded"`
}

// PickupTrailer is the trailer a pickup plan was made for.
type PickupTrailer struct {
	TrailerID  string             `json:"trailerId"`
	UnitNumber string             `json:"unitNumber"`
	Kind       shared.TrailerKind `json:"kind"`
	State      string             `json:"state"`
	Location   *shared.Location   `json:"location"`
	LoadState  shared.LoadState   `json:"loadState"`
	Hold       *string            `json:"hold"`
}

// PickupStep is one step of a pickup preparation plan. The person executes it through the L3 tool it names.
type PickupStep struct {
	Sequence int `json:"sequence"`
	// Kind is INSPECTION, SEAL_CHECK or MOVE_TO_DOOR.
	Kind string `json:"kind"`
	// StartBy is the latest instant the step may start; FinishBy when it must be done.
	StartBy  time.Time `json:"startBy"`
	FinishBy time.Time `json:"finishBy"`
	Minutes  int       `json:"minutes"`
	// DurationSource is POLICY_LEASE (the hostler lease of the yard policy) or PLANNING_ALLOWANCE (no duration
	// exists in the model for the step: ADR 0021 fixes one).
	DurationSource string `json:"durationSource"`
	Detail         string `json:"detail"`
	// Tool is the existing L3 tool that carries the step out, and Arguments the arguments to give it (the
	// caller adds idempotencyKey and the attribution arguments); empty when the step has no tool call.
	Tool      string         `json:"tool"`
	Authority string         `json:"authority"`
	Arguments map[string]any `json:"arguments"`
}

// PickupPlan is the answer of ProposePickupPlan (YF-36): advice, no write.
type PickupPlan struct {
	SiteID   *string   `json:"siteId"`
	AsOf     time.Time `json:"asOf"`
	PickupAt time.Time `json:"pickupAt"`
	// AppointmentID is the appointment reference the plan was asked for, null when it was asked by trailer.
	AppointmentID *string        `json:"appointmentId"`
	Trailer       *PickupTrailer `json:"trailer"`
	// DoorCode is the door the trailer is at or the plan proposes; null when none.
	DoorCode *string      `json:"doorCode"`
	Steps    []PickupStep `json:"steps"`
	// RequiredMinutes, AvailableMinutes, SlackMinutes and ShortfallMinutes: see the yardplan package.
	RequiredMinutes  int64 `json:"requiredMinutes"`
	AvailableMinutes int64 `json:"availableMinutes"`
	SlackMinutes     int64 `json:"slackMinutes"`
	ShortfallMinutes int64 `json:"shortfallMinutes"`
	// Escalate is true when a person must decide; EscalationReasons are the codes.
	Escalate          bool     `json:"escalate"`
	EscalationReasons []string `json:"escalationReasons"`
}

// GatePolicy is the clock the gap read measured against.
type GatePolicy struct {
	Declared        bool `json:"declared"`
	FreeTimeMinutes *int `json:"freeTimeMinutes"`
}

// CheckOutGap is a visit still CHECKED_IN past the policy time, with its evidence.
type CheckOutGap struct {
	// Code is CHECKOUT_MISSING_PAST_POLICY_TIME.
	Code    string `json:"code"`
	VisitID string `json:"visitId"`
	// ArrivedAt is the recorded gate-in.
	ArrivedAt     time.Time `json:"arrivedAt"`
	MinutesOnSite int64     `json:"minutesOnSite"`
	LimitMinutes  int64     `json:"limitMinutes"`
	OverMinutes   int64     `json:"overMinutes"`
	// LimitSource is FREE_TIME or DWELL_THRESHOLD: which policy number the visit was judged against.
	LimitSource string `json:"limitSource"`
	// TrailerIDs are the trailers the visit brought.
	TrailerIDs []string `json:"trailerIds"`
}

// UnseenTrailer is a unit a closed yard check saw that the board does not hold.
type UnseenTrailer struct {
	// Code is SEEN_BY_YARD_CHECK_ABSENT_FROM_BOARD.
	Code         string    `json:"code"`
	UnitNumber   string    `json:"unitNumber"`
	YardCheckID  string    `json:"yardCheckId"`
	LocationCode string    `json:"locationCode"`
	SeenAt       time.Time `json:"seenAt"`
}

// GateRecordGaps is the answer of ListGateRecordGaps (YF-37): findings with evidence; nothing is corrected.
type GateRecordGaps struct {
	SiteID string     `json:"siteId"`
	AsOf   time.Time  `json:"asOf"`
	Policy GatePolicy `json:"policy"`
	// MissingCheckOuts are the visits past the policy time, the most over first.
	MissingCheckOuts []CheckOutGap `json:"missingCheckOuts"`
	// UnseenTrailers are the units seen by a closed yard check and absent from the board.
	UnseenTrailers []UnseenTrailer `json:"unseenTrailers"`
	// UnjudgedVisitIds are the open visits the policy has no number to judge (no free time and no dwell
	// threshold for the kinds they brought): "no gap" never means "judged" for these.
	UnjudgedVisitIDs []string `json:"unjudgedVisitIds"`
	// CheckedYardChecks is how many of the latest closed yard checks were read.
	CheckedYardChecks int `json:"checkedYardChecks"`
	// Truncated is true when more open visits exist than the read bound.
	Truncated bool `json:"truncated"`
}

// SiteEvent is one recorded event of a visit with its timestamp.
type SiteEvent struct {
	Event string    `json:"event"`
	At    time.Time `json:"at"`
}

// TimeOnSite is the answer of CheckTimeOnSite (YF-38): the time the gate record supports, in minutes.
type TimeOnSite struct {
	VisitID string `json:"visitId"`
	SiteID  string `json:"siteId"`
	// Status is ON_SITE (gate-in, no gate-out yet), CHECKED_OUT or REJECTED.
	Status  string     `json:"status"`
	GateIn  time.Time  `json:"gateIn"`
	GateOut *time.Time `json:"gateOut"`
	AsOf    time.Time  `json:"asOf"`
	// RecordedMinutes is whole minutes from gate-in to gate-out (to asOf while on site).
	RecordedMinutes int64 `json:"recordedMinutes"`
	// Events are the recorded events with their timestamps, oldest first.
	Events []SiteEvent `json:"events"`
	// ClaimedMinutes, DifferenceMinutes (claimed minus recorded) and Verdict are present only when a claim was given.
	ClaimedMinutes    *int64  `json:"claimedMinutes"`
	DifferenceMinutes *int64  `json:"differenceMinutes"`
	Verdict           *string `json:"verdict"`
}
