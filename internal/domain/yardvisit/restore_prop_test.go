package yardvisit_test

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardvisit"
)

// rpCorruption breaks one documented rule of a persisted visit.
type rpCorruption struct {
	name    string
	applies func(yardvisit.Snapshot) bool
	apply   func(*yardvisit.Snapshot)
}

func rpAny(yardvisit.Snapshot) bool { return true }

func rpIn(states ...yardvisit.State) func(yardvisit.Snapshot) bool {
	return func(s yardvisit.Snapshot) bool {
		for _, st := range states {
			if s.State == st {
				return true
			}
		}
		return false
	}
}

var rpCorruptions = []rpCorruption{
	{"unknown state", rpAny, func(s *yardvisit.Snapshot) { s.State = "LOST" }},
	{"version 0", rpAny, func(s *yardvisit.Snapshot) { s.Version = 0 }},
	{"unknown carrier flag", rpAny, func(s *yardvisit.Snapshot) { s.CarrierFlag = "MAYBE" }},
	{"no arrival time", rpAny, func(s *yardvisit.Snapshot) { s.ArrivedAt = time.Time{} }},
	{"blank plate", rpAny, func(s *yardvisit.Snapshot) { s.Plate = " " }},
	{"flagged rejection", rpIn(yardvisit.Rejected), func(s *yardvisit.Snapshot) { s.CarrierFlag = yardvisit.FlagCarrierSuspended }},
	{"rejection with a purpose", rpIn(yardvisit.Rejected), func(s *yardvisit.Snapshot) { s.Purpose = shared.PurposeDrop }},
	{"rejection with trailers", rpIn(yardvisit.Rejected), func(s *yardvisit.Snapshot) { s.TrailersIn = []string{"trl-1"} }},
	{"rejection that left", rpIn(yardvisit.Rejected), func(s *yardvisit.Snapshot) { s.DepartedAt = s.ArrivedAt.Add(time.Hour) }},
	{"rejection without a reason", rpIn(yardvisit.Rejected), func(s *yardvisit.Snapshot) { s.Reason = "" }},
	{"rejection taking trailers", rpIn(yardvisit.Rejected), func(s *yardvisit.Snapshot) { s.TrailersOut = []string{"trl-1"} }},
	{"admitted with a reason", rpIn(yardvisit.CheckedIn, yardvisit.CheckedOut), func(s *yardvisit.Snapshot) { s.Reason = yardvisit.ReasonSiteRequest }},
	{"admitted without a purpose", rpIn(yardvisit.CheckedIn, yardvisit.CheckedOut), func(s *yardvisit.Snapshot) { s.Purpose = "" }},
	{"checked in but left", rpIn(yardvisit.CheckedIn), func(s *yardvisit.Snapshot) { s.DepartedAt = s.ArrivedAt.Add(time.Hour) }},
	{"checked in taking trailers", rpIn(yardvisit.CheckedIn), func(s *yardvisit.Snapshot) { s.TrailersOut = []string{"trl-1"} }},
	{"checked out without leaving", rpIn(yardvisit.CheckedOut), func(s *yardvisit.Snapshot) { s.DepartedAt = time.Time{} }},
}

// TestRestoreRefusesEveryBrokenRuleProp: a persisted visit the gate could have produced, with
// exactly one documented rule broken, is refused with a validation (or carrier) error; the
// same visit unbroken restores.
func TestRestoreRefusesEveryBrokenRuleProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		var v *yardvisit.Visit
		var err error
		switch rapid.SampledFrom([]yardvisit.State{yardvisit.CheckedIn, yardvisit.CheckedOut, yardvisit.Rejected}).Draw(rt, "state") {
		case yardvisit.Rejected:
			v, err = yardvisit.RejectAtGate(reject())
		case yardvisit.CheckedOut:
			in := checkIn()
			in.CarrierFlag = rapid.SampledFrom([]yardvisit.CarrierFlag{"", yardvisit.FlagCarrierSuspended}).Draw(rt, "flag")
			if v, err = yardvisit.CheckIn(in); err == nil {
				err = v.CheckOut(nil, t0.Add(time.Hour))
			}
		default:
			in := checkIn()
			in.CarrierFlag = rapid.SampledFrom([]yardvisit.CarrierFlag{"", yardvisit.FlagCarrierSuspended}).Draw(rt, "flag")
			v, err = yardvisit.CheckIn(in)
		}
		if err != nil {
			rt.Fatalf("building the visit: %v", err)
		}
		s := v.Snapshot()
		if _, err := yardvisit.Restore(s); err != nil {
			rt.Fatalf("Restore refused an unbroken %s visit: %v", s.State, err)
		}
		var usable []rpCorruption
		for _, c := range rpCorruptions {
			if c.applies(s) {
				usable = append(usable, c)
			}
		}
		c := rapid.SampledFrom(usable).Draw(rt, "corruption")
		c.apply(&s)
		got, err := yardvisit.Restore(s)
		if got != nil || (!errors.Is(err, shared.ErrValidation) && !errors.Is(err, shared.ErrInvalidCarrier)) {
			rt.Fatalf("Restore of a %s visit with %s = (%v, %v), want a validation error", v.State(), c.name, got, err)
		}
	})
}
