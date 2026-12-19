package usecases_test

import (
	"errors"
	"fmt"
	"sort"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/adapters/kafka/cloudevents"
	kafkaout "github.com/claudioed/yard-management/internal/adapters/outbound/kafka"
	"github.com/claudioed/yard-management/internal/application/outbox"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardvisit"
	"github.com/claudioed/yard-management/internal/testing/yardtest"
)

// smSpots is the yard of the model's site: three spots, no doors, the default policy (walk-ins
// go to the first free spot).
var smSpots = []string{"WH1-P1", "WH1-P2", "WH1-P3"}

// smIntegration is the ADR 0004 catalogue for the facts this model produces: true = the
// integration topic and its analytics twin (two CloudEvents), false = analytics only (one).
var smIntegration = map[string]bool{
	"VisitCheckedIn": true, "VisitCheckedOut": false, "YardMoveRequested": false, "YardMoveCompleted": false,
	"TrailerParked": false, "TrailerDeparted": true, "TrailerHeld": false, "TrailerHoldReleased": false,
}

type smVisit struct {
	id, plate, trailerID string
	open                 bool
}

type smTrailer struct {
	id, unit, moveID, visitID string
	state                     trailer.State
	held                      bool
}

// smModel is the independent model of the site: the visits by id, the trailers by id, which
// tractor plates have an open visit and which units are on site.
type smModel struct {
	visits   map[string]*smVisit
	trailers map[string]*smTrailer
}

func (m *smModel) openPlate(plate string) bool {
	for _, v := range m.visits {
		if v.open && v.plate == plate {
			return true
		}
	}
	return false
}

func (m *smModel) unitOnSite(unit string) bool {
	for _, t := range m.trailers {
		if t.unit == unit && t.state != trailer.Departed {
			return true
		}
	}
	return false
}

// freeSpots: a spot is taken by a PARKED trailer or reserved by the open move of an IN_MOVE one.
func (m *smModel) freeSpots() int {
	taken := 0
	for _, t := range m.trailers {
		if t.state == trailer.Parked || t.state == trailer.InMove {
			taken++
		}
	}
	return len(smSpots) - taken
}

type smHarness struct {
	env  *yardtest.Env
	cov  map[string]int
	m    smModel
	seen int
	enc  *kafkaout.Encoder
}

// published checks the events the command published since the last one, each one through the
// real outbox payload, the real Kafka encoder and the CloudEvents decoder: the names (in any
// order) and subjects are the model's, every message is CloudEvents 1.0 with the full type and
// the aggregate id as subject, and an integration fact goes out twice (events + analytics).
func (h *smHarness) published(t *rapid.T, what string, want map[string]string) {
	all := h.env.Store.Events()
	fresh := all[h.seen:]
	h.seen = len(all)
	var got, wantNames []string
	for _, e := range fresh {
		got = append(got, e.EventName())
		if subj, ok := want[e.EventName()]; !ok || subj != e.AggregateID() {
			t.Fatalf("%s published %s of %s, the model predicts %v", what, e.EventName(), e.AggregateID(), want)
		}
		h.wire(t, what, e)
	}
	for name := range want {
		wantNames = append(wantNames, name)
	}
	sort.Strings(got)
	sort.Strings(wantNames)
	if fmt.Sprint(got) != fmt.Sprint(wantNames) {
		t.Fatalf("%s published %v, the model predicts %v", what, got, wantNames)
	}
}

func (h *smHarness) wire(t *rapid.T, what string, e shared.Event) {
	payload, err := outbox.Payload(e)
	if err != nil {
		t.Fatalf("%s: outbox payload of %s: %v", what, e.EventName(), err)
	}
	msgs, cause, ok := h.enc.Encode(outbox.Row{EventID: fmt.Sprintf("ev-%d", h.seen), AggregType: e.Entity(), AggregID: e.AggregateID(), Payload: payload, OccurredAt: e.OccurredAt()})
	integration, known := smIntegration[e.EventName()]
	if !ok || !known {
		t.Fatalf("%s: %s is not encodable (%s) or not in the model's catalogue", what, e.EventName(), cause)
	}
	if want := map[bool]int{true: 2, false: 1}[integration]; len(msgs) != want {
		t.Fatalf("%s: %s went out %d times, want %d", what, e.EventName(), len(msgs), want)
	}
	for _, msg := range msgs {
		ev, err := cloudevents.Decode(msg.Value)
		if err != nil || ev.SpecVersion() != "1.0" || ev.Type() != "com.warehouse.wms.yard-management."+e.Entity()+"."+e.EventName() ||
			ev.Subject() != e.AggregateID() || string(msg.Key) != e.AggregateID() {
			t.Fatalf("%s: %s on %s decodes to %v (type %q subject %q): %v", what, e.EventName(), msg.Topic, ev, ev.Type(), ev.Subject(), err)
		}
	}
}

func (h *smHarness) refused(t *rapid.T, what string, err, want error) {
	if !errors.Is(err, want) {
		t.Fatalf("%s: %v, the model predicts %v", what, err, want)
	}
	h.cov[what+"-refused"]++
	h.published(t, what, nil)
}

// CheckIn is a DROP walk-in with one trailer: refused for a plate with an open visit, a unit
// already on site, or a yard without a free spot; otherwise the visit is CHECKED_IN and the
// visiting driver's move CLAIMED.
func (h *smHarness) CheckIn(t *rapid.T) {
	plate := rapid.SampledFrom([]string{"P1", "P2", "P3", "P4", "P5"}).Draw(t, "plate")
	unit := rapid.SampledFrom([]string{"U1", "U2", "U3", "U4", "U5"}).Draw(t, "unit")
	out, err := h.env.Yard.CheckInVisit(h.env.Ctx, usecases.CheckInInput{
		SiteID: "WH1", Carrier: "Acme Freight", CarrierSCAC: "ACME", TractorPlate: plate, Purpose: "DROP",
		Trailers: []usecases.TrailerInput{{UnitNumber: unit, Kind: "DRY_VAN", LoadState: "LOADED"}},
	})
	switch {
	case h.m.openPlate(plate):
		h.refused(t, "checkIn", err, yardvisit.ErrVisitAlreadyOpen)
		return
	case h.m.unitOnSite(unit):
		h.refused(t, "checkIn", err, trailer.ErrTrailerAlreadyOnSite)
		return
	case h.m.freeSpots() == 0:
		h.refused(t, "checkIn", err, usecases.ErrNoFreeSpot)
		return
	case err != nil:
		t.Fatalf("CheckInVisit(%s, %s): %v, the model accepts it", plate, unit, err)
	}
	h.cov["checkIn"]++
	if out.Visit.State != string(yardvisit.CheckedIn) || len(out.Trailers) != 1 || len(out.Moves) != 1 || out.Moves[0].State != "CLAIMED" ||
		out.Moves[0].Performer != "VISITING_DRIVER" || out.Trailers[0].State != string(trailer.InMove) {
		t.Fatalf("CheckInVisit answered %+v", out)
	}
	if _, dup := h.m.visits[out.Visit.VisitID]; dup {
		t.Fatalf("CheckInVisit reused the visit id %s", out.Visit.VisitID)
	}
	v := &smVisit{id: out.Visit.VisitID, plate: plate, trailerID: out.Trailers[0].TrailerID, open: true}
	tr := &smTrailer{id: v.trailerID, unit: unit, moveID: out.Moves[0].MoveID, visitID: v.id, state: trailer.InMove}
	h.m.visits[v.id], h.m.trailers[tr.id] = v, tr
	h.published(t, "checkIn", map[string]string{"VisitCheckedIn": v.id, "YardMoveRequested": tr.moveID})
}

func (h *smHarness) pickTrailer(t *rapid.T) *smTrailer {
	ids := []string{"trl-unknown"}
	for id := range h.m.trailers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	id := rapid.SampledFrom(ids).Draw(t, "trailer")
	if tr, ok := h.m.trailers[id]; ok {
		return tr
	}
	return &smTrailer{id: id}
}

// CompleteMove finishes the visiting driver's move: the trailer is PARKED at its spot.
func (h *smHarness) CompleteMove(t *rapid.T) {
	tr := h.pickTrailer(t)
	if tr.moveID == "" {
		_, err := h.env.Yard.CompleteMove(h.env.Ctx, usecases.CompleteMoveInput{MoveID: "mv-unknown"})
		h.refused(t, "complete", err, usecases.ErrMoveNotFound)
		return
	}
	mv, err := h.env.Yard.CompleteMove(h.env.Ctx, usecases.CompleteMoveInput{MoveID: tr.moveID})
	if tr.state != trailer.InMove {
		h.refused(t, "complete", err, shared.ErrIllegalTransition)
		return
	}
	if err != nil || mv.State != "COMPLETED" {
		t.Fatalf("CompleteMove(%s) = (%+v, %v), the model completes it", tr.moveID, mv, err)
	}
	h.cov["complete"]++
	tr.state = trailer.Parked
	h.published(t, "complete", map[string]string{"TrailerParked": tr.id, "YardMoveCompleted": tr.moveID})
}

// CheckOut lets a visit leave, alone (a drop) or with its own trailer, which must be released
// (PARKED, no open move); a held trailer is released too (Y-2 does not look at holds).
func (h *smHarness) CheckOut(t *rapid.T) {
	ids := []string{"visit-unknown"}
	for id := range h.m.visits {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	v, ok := h.m.visits[rapid.SampledFrom(ids).Draw(t, "visit")]
	if !ok {
		_, err := h.env.Yard.CheckOutVisit(h.env.Ctx, "visit-unknown", nil)
		h.refused(t, "checkOut", err, usecases.ErrVisitNotFound)
		return
	}
	take := rapid.Bool().Draw(t, "takeTrailer")
	var out []string
	if take {
		out = []string{v.trailerID}
	}
	_, err := h.env.Yard.CheckOutVisit(h.env.Ctx, v.id, out)
	tr := h.m.trailers[v.trailerID]
	switch {
	case !v.open:
		h.refused(t, "checkOut", err, shared.ErrIllegalTransition)
		return
	case take && tr.state != trailer.Parked:
		h.refused(t, "checkOut", err, yardvisit.ErrTrailerNotReleased)
		return
	case err != nil:
		t.Fatalf("CheckOutVisit(%s, %v): %v, the model accepts it", v.id, out, err)
	}
	v.open = false
	want := map[string]string{"VisitCheckedOut": v.id}
	if take {
		h.cov["checkOut-with-trailer"]++
		tr.state = trailer.Departed
		want["TrailerDeparted"] = tr.id
	} else {
		h.cov["checkOut-drop"]++
	}
	h.published(t, "checkOut", want)
}

// Hold places or releases a hold on a trailer still on site.
func (h *smHarness) Hold(t *rapid.T) {
	tr := h.pickTrailer(t)
	place := rapid.Bool().Draw(t, "place")
	var err error
	if place {
		_, err = h.env.Yard.PlaceHold(h.env.Ctx, tr.id, trailer.HoldDamaged)
	} else {
		_, err = h.env.Yard.ReleaseHold(h.env.Ctx, tr.id)
	}
	switch {
	case tr.unit == "":
		h.refused(t, "hold", err, usecases.ErrTrailerNotFound)
	case place && tr.state == trailer.Departed:
		h.refused(t, "hold", err, shared.ErrIllegalTransition)
	case place && tr.held:
		h.refused(t, "hold", err, trailer.ErrTrailerOnHold)
	case !place && !tr.held:
		h.refused(t, "hold", err, trailer.ErrTrailerNotOnHold)
	case err != nil:
		t.Fatalf("hold place=%v on %s: %v, the model accepts it", place, tr.id, err)
	case place:
		h.cov["hold"]++
		tr.held = true
		h.published(t, "hold", map[string]string{"TrailerHeld": tr.id})
	default:
		h.cov["release"]++
		tr.held = false
		h.published(t, "hold", map[string]string{"TrailerHoldReleased": tr.id})
	}
}

// check: what the service reads back is the model.
func (h *smHarness) check(t *rapid.T) {
	for _, v := range h.m.visits {
		got, err := h.env.Yard.GetVisit(h.env.Ctx, v.id)
		want := string(yardvisit.CheckedOut)
		if v.open {
			want = string(yardvisit.CheckedIn)
		}
		if err != nil || got.State != want {
			t.Fatalf("visit %s reads %+v (%v), the model says %s", v.id, got, err, want)
		}
	}
	for _, tr := range h.m.trailers {
		got, err := h.env.Yard.GetTrailer(h.env.Ctx, tr.id)
		if err != nil || got.State != string(tr.state) || (got.Hold != nil) != tr.held {
			t.Fatalf("trailer %s reads %+v (%v), the model says %s held=%v", tr.id, got, err, tr.state, tr.held)
		}
	}
}

func runServiceModel(t *testing.T, cov map[string]int) {
	rapid.Check(t, func(rt *rapid.T) {
		env := yardtest.New()
		env.Site("WH1", smSpots, map[string]string{})
		h := &smHarness{env: env, cov: map[string]int{}, m: smModel{visits: map[string]*smVisit{}, trailers: map[string]*smTrailer{}}, enc: kafkaout.NewEncoder()}
		rt.Repeat(map[string]func(*rapid.T){
			"checkIn": h.CheckIn, "complete": h.CompleteMove, "checkOut": h.CheckOut, "hold": h.Hold, "": h.check,
		})
		for k, n := range h.cov {
			cov[k] += n
		}
	})
}

// TestYardServiceModelProp: random check-ins, move completions, check-outs and holds through the
// application service over the in-memory adapters agree with a model of the site: every refusal
// is the documented error and publishes nothing, every acceptance publishes exactly the
// predicted facts, each one a CloudEvents 1.0 message of the full type with the aggregate id as
// subject, on both topics for an integration fact and on analytics only otherwise.
func TestYardServiceModelProp(t *testing.T) { runServiceModel(t, map[string]int{}) }

// TestYardServiceModelPropCoverage: the generators reach every outcome, including a full yard.
func TestYardServiceModelPropCoverage(t *testing.T) {
	cov := map[string]int{}
	runServiceModel(t, cov)
	for _, o := range []string{
		"checkIn", "checkIn-refused", "complete", "complete-refused", "checkOut-drop", "checkOut-with-trailer", "checkOut-refused",
		"hold", "release", "hold-refused",
	} {
		if cov[o] == 0 {
			t.Errorf("outcome %s never reached: %v", o, cov)
		}
	}
}
