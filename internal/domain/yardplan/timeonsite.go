package yardplan

import (
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// MaxClaimedMinutes bounds a claimed figure: 366 days of minutes. A carrier claim
// beyond that is a typing error, not a dwell.
const MaxClaimedMinutes = 527040

// StayStatus is where a visit stands in the gate record.
type StayStatus string

// The stay statuses.
const (
	// StatusOnSite: gate-in recorded, no gate-out yet; the minutes run to now.
	StatusOnSite StayStatus = "ON_SITE"
	// StatusCheckedOut: gate-in and gate-out both recorded.
	StatusCheckedOut StayStatus = "CHECKED_OUT"
	// StatusRejected: the gate turned the visit away; it was never on site.
	StatusRejected StayStatus = "REJECTED"
)

// ClaimVerdict compares a claimed figure with the record.
type ClaimVerdict string

// The claim verdicts.
const (
	ClaimMatchesRecord ClaimVerdict = "MATCHES_RECORD"
	ClaimExceedsRecord ClaimVerdict = "EXCEEDS_RECORD"
	ClaimBelowRecord   ClaimVerdict = "BELOW_RECORD"
)

// Stay is the gate record of one visit: the instants the gate wrote down.
type Stay struct {
	VisitID string
	Status  StayStatus
	// GateIn is the recorded arrival; GateOut the recorded departure (zero unless
	// the visit is CHECKED_OUT).
	GateIn  time.Time
	GateOut time.Time
}

// TimeOnSite is the answer of CheckTimeOnSite: what the record supports, in minutes.
// It never carries an amount of money.
type TimeOnSite struct {
	VisitID string
	Status  StayStatus
	GateIn  time.Time
	// GateOut is nil while the visit is still on site, and for a rejected one.
	GateOut *time.Time
	// AsOf is the instant the figure was measured at (it matters while ON_SITE).
	AsOf time.Time
	// RecordedMinutes is the whole minutes from gate-in to gate-out, or to AsOf
	// while on site; 0 for a rejected visit.
	RecordedMinutes int64
	// ClaimedMinutes, DifferenceMinutes and Verdict are set only when a claim was
	// given. DifferenceMinutes is claimed minus recorded: positive when the claim
	// is longer than the record.
	ClaimedMinutes    *int64
	DifferenceMinutes *int64
	Verdict           ClaimVerdict
}

// CheckTimeOnSite states the time the gate record supports for a visit and, when
// a claimed figure is given, how far it is from the record (YF-38). The
// recorded minutes are counted the way VisitCheckedOut counts onSiteMinutes: whole
// minutes, a partial one not counted, never negative.
func CheckTimeOnSite(s Stay, claimed *int64, now time.Time) (TimeOnSite, error) {
	if err := validateStay(s); err != nil {
		return TimeOnSite{}, err
	}
	if claimed != nil && (*claimed < 0 || *claimed > MaxClaimedMinutes) {
		return TimeOnSite{}, shared.Invalid("claimed minutes must be between 0 and %d", MaxClaimedMinutes)
	}
	out := TimeOnSite{VisitID: s.VisitID, Status: s.Status, GateIn: s.GateIn.UTC(), AsOf: now.UTC()}
	switch s.Status {
	case StatusCheckedOut:
		gateOut := s.GateOut.UTC()
		out.GateOut = &gateOut
		out.RecordedMinutes = DwellMinutes(s.GateIn, s.GateOut)
	case StatusOnSite:
		out.RecordedMinutes = DwellMinutes(s.GateIn, now)
	}
	if claimed != nil {
		c := *claimed
		diff := c - out.RecordedMinutes
		out.ClaimedMinutes, out.DifferenceMinutes, out.Verdict = &c, &diff, verdictOf(diff)
	}
	return out, nil
}

func validateStay(s Stay) error {
	if err := shared.Require("visit id", s.VisitID, 64); err != nil {
		return err
	}
	if s.GateIn.IsZero() {
		return shared.Invalid("a visit has a recorded gate-in")
	}
	switch s.Status {
	case StatusOnSite, StatusRejected:
		return nil
	case StatusCheckedOut:
		if s.GateOut.IsZero() {
			return shared.Invalid("a checked-out visit has a recorded gate-out")
		}
		return nil
	}
	return shared.Invalid("stay status %q is not valid", s.Status)
}

func verdictOf(diff int64) ClaimVerdict {
	if diff > 0 {
		return ClaimExceedsRecord
	}
	if diff < 0 {
		return ClaimBelowRecord
	}
	return ClaimMatchesRecord
}
