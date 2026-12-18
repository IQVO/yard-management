package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sort"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/yard-management/internal/analytics/report"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
)

// Never-failing fakes: with them every outcome of HandleMessage is deterministic (not a
// CloudEvent, unknown type, payload that never decodes, a blank natural id, an event the
// projection can never validate). The consumer contract is that such a message is logged and
// skipped (nil) or marked poison (a *deadLetterError the run loop dead-letters). Any other
// error would make the consumer retry the same message forever; a panic would kill the process.
type (
	fzDock       struct{}
	fzFacility   struct{}
	fzInbound    struct{}
	fzProjection struct{}
)

func (fzDock) ApplyAppointment(context.Context, string, usecases.AppointmentFact) error { return nil }
func (fzDock) ScheduleClosure(context.Context, string, views.Closure) error             { return nil }
func (fzDock) LiftClosure(context.Context, string, string) error                        { return nil }
func (fzDock) ApplyCarrierRegistered(context.Context, string, views.Carrier, time.Time) error {
	return nil
}

func (fzDock) ApplyCarrierSuspended(context.Context, string, string, string, int64, time.Time) error {
	return nil
}

func (fzDock) ApplyCarrierReinstated(context.Context, string, string, int64, time.Time) error {
	return nil
}

func (fzFacility) ApplyZone(context.Context, string, string, string) error { return nil }
func (fzFacility) ApplySlot(context.Context, string, string, string, string, string, string) error {
	return nil
}
func (fzFacility) DecommissionSlot(context.Context, string, string) error { return nil }

func (fzInbound) RegisterAsn(context.Context, string, string) error        { return nil }
func (fzInbound) CancelAsn(context.Context, string, string) error          { return nil }
func (fzInbound) OpenReceipt(context.Context, string, views.Receipt) error { return nil }
func (fzInbound) CloseReceipt(context.Context, string, string, string, time.Time) error {
	return nil
}

func (fzProjection) Apply(context.Context, report.Event) (bool, error) { return true, nil }

type fzReader struct{}

func (fzReader) FetchMessage(context.Context) (kafkago.Message, error) {
	return kafkago.Message{}, io.EOF
}
func (fzReader) CommitMessages(context.Context, ...kafkago.Message) error { return nil }
func (fzReader) Close() error                                             { return nil }

type fzDLQ struct{}

func (fzDLQ) WriteDeadLetter(context.Context, string, kafkago.Message, error) error { return nil }
func (fzDLQ) Close() error                                                          { return nil }

func fzFactory() Factory {
	return Factory{
		NewReader:     func(string, string) Reader { return fzReader{} },
		NewDeadLetter: func(string) DeadLetterWriter { return fzDLQ{} },
	}
}

// fzConsumers builds the four yard consumers over the never-failing fakes, with a dead-letter
// writer wired (so a poison message surfaces as the marker error) and, for the same consumer
// without one, the documented "poison is committed past as nil" mode.
func fzConsumers(tb testing.TB) (consumers []*Consumer, types []string) {
	tb.Helper()
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	f := fzFactory()
	builders := []func() (*Consumer, error){
		func() (*Consumer, error) { return NewDockSchedulingConsumer(f, "g", fzDock{}, lg) },
		func() (*Consumer, error) { return NewFacilityConsumer(f, "g", fzFacility{}, lg) },
		func() (*Consumer, error) { return NewInboundReceivingConsumer(f, "g", fzInbound{}, lg) },
		func() (*Consumer, error) { return NewAnalyticsConsumer(f, "g", fzProjection{}, lg) },
	}
	seen := map[string]bool{"com.warehouse.wms.somebody.else.Unrelated": true}
	for _, b := range builders {
		c, err := b()
		if err != nil {
			tb.Fatalf("constructor: %v", err)
		}
		consumers = append(consumers, c)
		for t := range c.Handlers {
			seen[t] = true
		}
	}
	for t := range seen {
		types = append(types, t)
	}
	sort.Strings(types)
	return consumers, types
}

func fzCloudEvent(id, typ, subject string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ, "subject": subject,
		"time": "2026-11-05T12:00:00Z", "datacontenttype": "application/json",
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// fzCheck is the oracle: nil, or the poison marker; never another error.
func fzCheck(t *testing.T, c *Consumer, raw []byte) {
	t.Helper()
	err := c.HandleMessage(context.Background(), raw)
	if err == nil {
		return
	}
	var poison *deadLetterError
	if !errors.As(err, &poison) {
		t.Fatalf("%s returned the transient error %v for a never-failing use case (it would retry forever), message %q", c.Name, err, raw)
	}
}

// FuzzConsumersHandleEventData: a well-formed CloudEvents 1.0 envelope of any handled type around
// ANY data never panics a consumer and is either consumed (nil) or poison, never transient.
func FuzzConsumersHandleEventData(f *testing.F) {
	consumers, types := fzConsumers(f)
	seeds := []struct {
		typeIdx uint8
		id, sub string
		data    string
	}{
		{0, "ev-1", "appt-1", `{"appointment_id":"appt-1","site_id":"WH1","door_code":"WH1-D1","window_start":"2026-11-05T14:00:00Z","window_end":"2026-11-05T15:00:00Z","version":1}`},
		{1, "ev-2", "", `{"scac":"ACME","version":2,"reason":"insurance"}`},
		{2, "ev-3", "", `{"zoneId":"z1","siteCode":"WH1","locationCode":"WH1-P1","role":"Yard","spotKind":"HAZMAT"}`},
		{3, "ev-4", "", `{"asn_number":"ASN-1","receipt_id":"r1","closed_at":"2026-11-05T14:00:00Z"}`},
		{4, "ev-5", "trl-1", `{"trailer_id":"trl-1","site_id":"WH1","door_code":"WH1-D1","docked_at":"2026-11-05T14:20:00Z","version":3}`},
		{5, "ev-6", "visit-1", `{"visit_id":"visit-1","site_id":"WH1","arrived_at":"nope","trailers":[{"trailer_id":"t"}]}`},
		{6, "", "", `null`},
		{7, "ev-8", "", `[]`},
		{8, "ev-9", "", `{"discrepancies":{}}`},
	}
	for _, s := range seeds {
		f.Add(s.typeIdx, s.id, s.sub, []byte(s.data))
	}
	f.Fuzz(func(t *testing.T, typeIdx uint8, id, subject string, data []byte) {
		typ := types[int(typeIdx)%len(types)]
		raw := fzCloudEvent(id, typ, subject, data)
		if raw == nil {
			t.Skip()
		}
		for _, c := range consumers {
			fzCheck(t, c, raw)
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes on the topic never panic a consumer; a message that is
// not a CloudEvents 1.0 envelope is logged and committed past (nil), never dead-lettered.
func FuzzConsumersHandleRawMessage(f *testing.F) {
	consumers, types := fzConsumers(f)
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Add([]byte(`{"specversion":"0.3","id":"1","source":"/s","type":"` + types[0] + `"}`))
	f.Add(fzCloudEvent("1", types[0], "", []byte(`{}`)))
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, c := range consumers {
			err := c.HandleMessage(context.Background(), raw)
			if err == nil {
				continue
			}
			// Only a valid envelope of a handled type may be refused (as poison).
			var poison *deadLetterError
			if !errors.As(err, &poison) {
				t.Fatalf("%s returned the transient error %v for raw %q", c.Name, err, raw)
			}
		}
	})
}
