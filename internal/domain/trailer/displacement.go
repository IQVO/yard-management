package trailer

import (
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

// DisplacementReason says why the place a trailer stands at can no longer
// hold it (ADR 0022).
type DisplacementReason string

// Displacement reasons.
const (
	// DoorClosed: a dock-scheduling closure of the door became effective.
	DoorClosed DisplacementReason = "DOOR_CLOSED"
	// SlotRetired: facility-layout decommissioned the spot or door.
	SlotRetired DisplacementReason = "SLOT_RETIRED"
)

// Valid reports whether r is a known displacement reason.
func (r DisplacementReason) Valid() bool { return r == DoorClosed || r == SlotRetired }

// FlagDisplacement is the Trailer side of DisplacedTrailerRelocation when no
// relocation can be made: a PARKED or DOCKED trailer whose place closed or
// retired, and that the yard cannot move (no free compatible spot, door work
// in progress, still secured), raises TrailerDisplacementUnresolved naming its
// place, the reason and why it stays. A held trailer is relocated like any
// other: a hold refuses a door, not a spot. It is raised once per stay: a
// second call before the trailer leaves the place raises nothing and reports
// false. A trailer in a move or departed raises
// nothing.
func (t *Trailer) FlagDisplacement(reason DisplacementReason, detail string, at time.Time) (bool, error) {
	if !reason.Valid() {
		return false, shared.Invalid("displacement reason %q is not valid", reason)
	}
	if t.state != Parked && t.state != Docked {
		return false, nil
	}
	if !t.displacedAt.IsZero() && t.displacedFrom == t.loc.Code {
		return false, nil
	}
	t.displacedAt, t.displacedFrom = at.UTC(), t.loc.Code
	t.version++
	t.emit(TrailerDisplacementUnresolved{
		Header: t.header("TrailerDisplacementUnresolved", at), TrailerID: t.id, SiteID: t.site, VisitID: shared.Str(t.visitID),
		LocationKind: t.loc.Kind, LocationCode: t.loc.Code, Reason: reason, DoorWork: shared.Str(string(t.doorWorkAtDoor())),
		Detail: detail, FlaggedAt: shared.Stamp(at), Version: t.version,
	})
	return true, nil
}

// DisplacementFlaggedAt returns when the trailer was last flagged as
// displaced (zero when never) and the code of the place it was flagged at.
func (t *Trailer) DisplacementFlaggedAt() (time.Time, string) { return t.displacedAt, t.displacedFrom }

// WorkInProgress reports whether the trailer is DOCKED with door work
// IN_PROGRESS: loading or unloading is under way and the yard does not move it.
func (t *Trailer) WorkInProgress() bool { return t.state == Docked && t.work == WorkInProgress }

func (t *Trailer) doorWorkAtDoor() DoorWork {
	if t.state != Docked {
		return ""
	}
	return t.work
}

// TrailerDisplacementUnresolved: the trailer's place closed or retired and no
// relocation could be requested; the supervisor decides (integration).
type TrailerDisplacementUnresolved struct {
	shared.Header `json:"-"`
	TrailerID     string              `json:"trailer_id"`
	SiteID        string              `json:"site_id"`
	VisitID       *string             `json:"visit_id"`
	LocationKind  shared.LocationKind `json:"location_kind"`
	LocationCode  string              `json:"location_code"`
	Reason        DisplacementReason  `json:"reason"`
	DoorWork      *string             `json:"door_work"`
	Detail        string              `json:"detail"`
	FlaggedAt     string              `json:"flagged_at"`
	Version       int64               `json:"version"`
}

// clearDisplacement forgets the last flag: the trailer left the place it was
// flagged at, so a later stay there (or anywhere) is judged afresh.
func (t *Trailer) clearDisplacement() { t.displacedAt, t.displacedFrom = time.Time{}, "" }
