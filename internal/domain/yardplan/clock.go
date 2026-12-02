// Package yardplan holds the pure, deterministic decisions behind the four agent
// features of ADR 0021: the ranking of waiting trailers for the next free door
// (YF-35), the pickup preparation plan (YF-36), the gate-record gaps (YF-37) and
// the time-on-site check (YF-38). Every function takes facts and an instant and
// returns an answer: no I/O, no clock read, no randomness, no money (minutes only).
// The same input always gives the same answer in the same order, whatever order
// the caller listed the facts in.
package yardplan

import (
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// Basis says which policy number a remaining-minutes figure was measured against.
type Basis string

// The bases. The detention free time is the clock when the site declared one; a
// site without it falls back to the dwell threshold of the trailer's kind; a site
// with neither has no clock.
const (
	BasisFreeTime       Basis = "FREE_TIME"
	BasisDwellThreshold Basis = "DWELL_THRESHOLD"
	BasisNone           Basis = "NONE"
)

// Clock is the part of the yard policy that measures time on site: the detention
// free time in minutes (0 = none declared) and the dwell threshold per trailer
// kind (a kind without an entry has none).
type Clock struct {
	FreeTimeMinutes       int
	DwellThresholdMinutes map[shared.TrailerKind]int64
}

// Remaining returns the minutes left before the clock runs out for a trailer of
// the kind that has been on site for dwell minutes, and the basis it was measured
// against. It is negative or zero once the limit is reached. BasisNone means the
// policy has no number to measure against (the returned minutes are then 0).
func (c Clock) Remaining(kind shared.TrailerKind, dwell int64) (int64, Basis) {
	if c.FreeTimeMinutes > 0 {
		return int64(c.FreeTimeMinutes) - dwell, BasisFreeTime
	}
	if threshold := c.DwellThresholdMinutes[kind]; threshold > 0 {
		return threshold - dwell, BasisDwellThreshold
	}
	return 0, BasisNone
}

// DwellMinutes is the whole minutes from arrival to now, never negative. It
// counts the same way the aggregates do (trailer.DwellMinutes, the
// VisitCheckedOut onSiteMinutes): a partial minute is not counted.
func DwellMinutes(arrivedAt, now time.Time) int64 {
	return max(int64(now.Sub(arrivedAt)/time.Minute), 0)
}
