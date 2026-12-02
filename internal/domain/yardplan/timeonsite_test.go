package yardplan_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardplan"
)

func i64(v int64) *int64 { return &v }

func TestCheckTimeOnSite(t *testing.T) {
	in := t0.Add(-150 * time.Minute)
	out := t0.Add(-30 * time.Minute)
	onSite := yardplan.Stay{VisitID: "v1", Status: yardplan.StatusOnSite, GateIn: in}
	gone := yardplan.Stay{VisitID: "v2", Status: yardplan.StatusCheckedOut, GateIn: in, GateOut: out}
	cases := []struct {
		name        string
		stay        yardplan.Stay
		claimed     *int64
		wantMinutes int64
		wantDiff    *int64
		wantVerdict yardplan.ClaimVerdict
	}{
		{"still on site counts up to now", onSite, nil, 150, nil, ""},
		{"checked out counts to the gate-out", gone, nil, 120, nil, ""},
		{"claim equals the record", gone, i64(120), 120, i64(0), yardplan.ClaimMatchesRecord},
		{"claim above the record", gone, i64(200), 120, i64(80), yardplan.ClaimExceedsRecord},
		{"claim one above the record", gone, i64(121), 120, i64(1), yardplan.ClaimExceedsRecord},
		{"claim below the record", gone, i64(100), 120, i64(-20), yardplan.ClaimBelowRecord},
		{"claim one below the record", gone, i64(119), 120, i64(-1), yardplan.ClaimBelowRecord},
		{"claim of zero is a claim", gone, i64(0), 120, i64(-120), yardplan.ClaimBelowRecord},
		{"claim against a visit still on site", onSite, i64(180), 150, i64(30), yardplan.ClaimExceedsRecord},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := yardplan.CheckTimeOnSite(tc.stay, tc.claimed, t0)
			if err != nil {
				t.Fatalf("CheckTimeOnSite: %v", err)
			}
			if got.RecordedMinutes != tc.wantMinutes || got.Verdict != tc.wantVerdict {
				t.Fatalf("got %+v, want minutes %d verdict %q", got, tc.wantMinutes, tc.wantVerdict)
			}
			samePtr(t, "difference", got.DifferenceMinutes, tc.wantDiff)
			samePtr(t, "claimed echo", got.ClaimedMinutes, tc.claimed)
			if got.VisitID != tc.stay.VisitID || got.Status != tc.stay.Status || !got.GateIn.Equal(in) || !got.AsOf.Equal(t0) {
				t.Fatalf("facts not carried: %+v", got)
			}
		})
	}
}

func samePtr(t *testing.T, what string, got, want *int64) {
	t.Helper()
	if (got == nil) != (want == nil) || (want != nil && *got != *want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func TestCheckTimeOnSiteGateOutOnlyWhenRecorded(t *testing.T) {
	in := t0.Add(-60 * time.Minute)
	out := t0.Add(-10 * time.Minute)
	got, err := yardplan.CheckTimeOnSite(yardplan.Stay{VisitID: "v", Status: yardplan.StatusCheckedOut, GateIn: in, GateOut: out}, nil, t0)
	if err != nil || got.GateOut == nil || !got.GateOut.Equal(out) {
		t.Fatalf("checked out: %+v, %v", got, err)
	}
	got, err = yardplan.CheckTimeOnSite(yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite, GateIn: in}, nil, t0)
	if err != nil || got.GateOut != nil {
		t.Fatalf("on site must show no gate-out: %+v, %v", got, err)
	}
}

func TestCheckTimeOnSiteRejectedVisitWasNeverOnSite(t *testing.T) {
	got, err := yardplan.CheckTimeOnSite(yardplan.Stay{VisitID: "v", Status: yardplan.StatusRejected, GateIn: t0.Add(-time.Hour)}, i64(30), t0)
	if err != nil {
		t.Fatal(err)
	}
	if got.RecordedMinutes != 0 || got.GateOut != nil || got.Verdict != yardplan.ClaimExceedsRecord || *got.DifferenceMinutes != 30 {
		t.Fatalf("rejected = %+v", got)
	}
}

func TestCheckTimeOnSiteFloorsPartialMinutesAndNeverGoesNegative(t *testing.T) {
	got, err := yardplan.CheckTimeOnSite(yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite, GateIn: t0.Add(-90*time.Minute - 59*time.Second)}, nil, t0)
	if err != nil || got.RecordedMinutes != 90 {
		t.Fatalf("partial minute: %+v, %v", got, err)
	}
	got, err = yardplan.CheckTimeOnSite(yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite, GateIn: t0.Add(time.Hour)}, nil, t0)
	if err != nil || got.RecordedMinutes != 0 {
		t.Fatalf("gate-in in the future: %+v, %v", got, err)
	}
}

func TestCheckTimeOnSiteRefusesBadInput(t *testing.T) {
	in := t0.Add(-time.Hour)
	cases := []struct {
		name    string
		stay    yardplan.Stay
		claimed *int64
	}{
		{"negative claim", yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite, GateIn: in}, i64(-1)},
		{"claim above the cap", yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite, GateIn: in}, i64(yardplan.MaxClaimedMinutes + 1)},
		{"checked out without a gate-out", yardplan.Stay{VisitID: "v", Status: yardplan.StatusCheckedOut, GateIn: in}, nil},
		{"unknown status", yardplan.Stay{VisitID: "v", Status: "LOST", GateIn: in}, nil},
		{"no gate-in", yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite}, nil},
		{"no visit id", yardplan.Stay{Status: yardplan.StatusOnSite, GateIn: in}, nil},
	}
	for _, tc := range cases {
		if _, err := yardplan.CheckTimeOnSite(tc.stay, tc.claimed, t0); !errors.Is(err, shared.ErrValidation) {
			t.Errorf("%s: err = %v, want a validation error", tc.name, err)
		}
	}
	// The cap itself is a valid claim.
	if _, err := yardplan.CheckTimeOnSite(yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite, GateIn: in}, i64(yardplan.MaxClaimedMinutes), t0); err != nil {
		t.Errorf("claim at the cap refused: %v", err)
	}
}

// Property: for any claim the difference is claimed minus recorded, the verdict
// agrees with its sign, and the recorded minutes never depend on the claim.
func TestCheckTimeOnSiteDifferenceProperty(t *testing.T) {
	stay := yardplan.Stay{VisitID: "v", Status: yardplan.StatusOnSite, GateIn: t0.Add(-137 * time.Minute)}
	base, err := yardplan.CheckTimeOnSite(stay, nil, t0)
	if err != nil {
		t.Fatal(err)
	}
	for claim := int64(0); claim < 400; claim += 7 {
		got, err := yardplan.CheckTimeOnSite(stay, i64(claim), t0)
		if err != nil {
			t.Fatal(err)
		}
		if got.RecordedMinutes != base.RecordedMinutes || *got.DifferenceMinutes != claim-got.RecordedMinutes {
			t.Fatalf("claim %d: %+v", claim, got)
		}
		want := yardplan.ClaimMatchesRecord
		switch {
		case claim > got.RecordedMinutes:
			want = yardplan.ClaimExceedsRecord
		case claim < got.RecordedMinutes:
			want = yardplan.ClaimBelowRecord
		}
		if got.Verdict != want {
			t.Fatalf("claim %d verdict = %s, want %s", claim, got.Verdict, want)
		}
	}
}
