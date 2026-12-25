// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// OutboxStore is a store's alerts, channels and the outbox their firings
// fill.
type OutboxStore interface {
	alert.Repository
	notify.Repository
}

// newChannel returns a channel of owner to create.
func newChannel(owner id.ID, name string, enabled bool, at int64) notify.Channel {
	return notify.Channel{
		ID: id.New(time.UnixMilli(at)), Owner: owner, Kind: notify.Webhook, Name: name, Settings: map[string]string{"url": "receiver-" + name},
		Secrets: "v1:sealed", Enabled: enabled, Version: 1, CreatedAt: at, UpdatedAt: at,
	}
}

// priceAlert returns an alert of owner on the given channels to create.
func priceAlert(at int64, channels ...id.ID) alert.Alert {
	return alert.Alert{
		ID: id.New(time.UnixMilli(at)), Name: "a", Instrument: "fake:DEMO", TF: marketdata.TF1m, Policy: alert.OncePerBar, Enabled: true,
		Version: 1, Channels: channels, Message: "{{.Alert.Name}}",
		Condition: alert.Condition{Op: alert.GreaterThan, A: alert.Operand{Kind: alert.Price}, B: &alert.Operand{Kind: alert.Value, Value: 1}},
	}
}

// sortIDs sorts ids as alert validation does.
func sortIDs(ids ...id.ID) []id.ID {
	slices.SortFunc(ids, func(a, b id.ID) int { return slices.Compare(a[:], b[:]) })
	return ids
}

// TestOutbox runs the notify.Outbox and delivery contract on the rows alert
// commits write. newStore must return an empty, migrated store each time it
// is called.
func TestOutbox(t *testing.T, newStore func(t *testing.T) OutboxStore) {
	s := newStore(t)
	ctx := t.Context()
	owner, stranger := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0))
	on, off := newChannel(owner, "on", true, T0+1), newChannel(owner, "off", false, T0+2)
	for _, c := range []notify.Channel{on, off} {
		if err := s.CreateChannel(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	a := priceAlert(T0+3, sortIDs(on.ID, off.ID)...)
	if err := s.CreateAlert(ctx, owner, a); err != nil {
		t.Fatal(err)
	}
	ev := alert.Event{ID: id.New(time.UnixMilli(T0 + 4)), Alert: a.ID, BarT: T0, FiredAt: T0, Values: alert.Values{A: 2, B: 1, Upper: alert.NA, Ref: alert.NA}}
	if err := s.Commit(ctx, alert.Commit{Events: []alert.Event{ev}, At: T0, Generations: map[id.ID]int32{a.ID: 0}}); err != nil {
		t.Fatal(err)
	}

	backlog := func(wantPending, wantFailed int64) {
		t.Helper()
		if p, f, err := s.Backlog(ctx); err != nil || p != wantPending || f != wantFailed {
			t.Errorf("backlog = %d pending, %d failed, %v; want %d and %d", p, f, err, wantPending, wantFailed)
		}
	}
	backlog(2, 0)
	claimed, err := s.Claim(ctx, T0, T0+100, 10)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]notify.Delivery{}
	for _, d := range claimed {
		keys[d.Key] = d
	}
	app, toOn := keys[alert.AppKey(ev.ID)], keys[alert.ChannelKey(ev.ID, on.ID)]
	if len(claimed) != 2 || app.Channel != (id.ID{}) || toOn.Channel != on.ID || toOn.Event != ev.ID || toOn.Attempts != 1 {
		t.Fatalf("claimed %+v, want the app's delivery and the enabled channel's, at attempt 1, and none to the disabled one", claimed)
	}
	if again, err := s.Claim(ctx, T0+99, T0+200, 10); err != nil || len(again) != 0 {
		t.Fatalf("claim within the lease = %+v, %v, want nothing", again, err)
	}
	if again, err := s.Claim(ctx, T0+100, T0+200, 1); err != nil || len(again) != 1 || again[0].Key != app.Key || again[0].Attempts != 2 {
		t.Fatalf("claim one after the lease = %+v, %v, want the older delivery at attempt 2", again, err)
	}

	finish := func(d notify.Delivery, at int64, r notify.Result, st notify.Status, status int32, msg string, problem *string) {
		t.Helper()
		f := notify.Finish{
			Attempt: notify.Attempt{ID: id.New(time.UnixMilli(at)), Delivery: d.ID, At: at, DurationMS: 12, Result: r, HTTPStatus: status, Error: msg},
			Status:  st, NextAt: at + 1000, Problem: problem, Channel: d.Channel,
		}
		if err := s.Finish(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	finish(app, T0+300, notify.OK, notify.Delivered, 0, "", nil)
	finish(toOn, T0+300, notify.Retry, notify.Pending, 503, "the receiver answered 503", nil)
	if again, _ := s.Claim(ctx, T0+1299, T0+2000, 10); len(again) != 0 {
		t.Fatalf("claim before the retry is due = %+v, want nothing", again)
	}
	ds, err := s.Deliveries(ctx, owner, "", id.ID{}, id.ID{}, 10)
	if err != nil || len(ds) != 1 {
		t.Fatalf("deliveries = %+v, %v, want the one to a channel", ds, err)
	}
	if d := ds[0]; d.ID != toOn.ID || d.Alert != a.ID || d.AlertName != "a" || d.Channel != on.ID || d.ChannelName != "on" || d.Kind != notify.Webhook ||
		d.Status != notify.Pending || d.Attempts != 1 || d.NextAt != T0+1300 || d.LastError != "the receiver answered 503" {
		t.Errorf("delivery %+v", d)
	}
	for _, q := range []struct {
		owner  id.ID
		status notify.Status
	}{{stranger, ""}, {owner, notify.Failed}} {
		if ds, err := s.Deliveries(ctx, q.owner, q.status, id.ID{}, id.ID{}, 10); err != nil || len(ds) != 0 {
			t.Errorf("deliveries of %v, status %q = %+v, %v, want none", q.owner, q.status, ds, err)
		}
	}
	if ds, err := s.Deliveries(ctx, owner, notify.Pending, id.ID{}, toOn.ID, 10); err != nil || len(ds) != 0 {
		t.Errorf("deliveries before the only one = %+v, %v, want none", ds, err)
	}
	if ds, err := s.Deliveries(ctx, owner, "", a.ID, id.ID{}, 10); err != nil || len(ds) != 1 || ds[0].ID != toOn.ID {
		t.Errorf("deliveries of the alert = %+v, %v, want its one", ds, err)
	}
	if ds, err := s.Deliveries(ctx, owner, "", ev.ID, id.ID{}, 10); err != nil || len(ds) != 0 {
		t.Errorf("deliveries of another alert = %+v, %v, want none", ds, err)
	}

	if err := s.RetryDelivery(ctx, owner, toOn.ID, T0+400); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("retry a pending delivery = %v, want ErrNotFound", err)
	}
	problem := "the receiver answered 404"
	finish(toOn, T0+500, notify.Fail, notify.Failed, 404, problem, &problem)
	if c, err := s.ChannelByID(ctx, on.ID); err != nil || c.Problem != problem {
		t.Errorf("channel after failing for good = %+v, %v, want its problem set", c, err)
	}
	backlog(0, 1)
	d, as, err := s.Delivery(ctx, owner, toOn.ID)
	if err != nil || d.Status != notify.Failed || len(as) != 2 || as[0].HTTPStatus != 503 || as[1].HTTPStatus != 404 ||
		as[1].Result != notify.Fail || as[1].Error != problem || as[1].DurationMS != 12 || as[1].At != T0+500 {
		t.Fatalf("delivery = %+v with attempts %+v, %v; want failed with both attempts, oldest first", d, as, err)
	}
	if _, _, err := s.Delivery(ctx, stranger, toOn.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("another owner's delivery = %v, want ErrNotFound", err)
	}
	if _, _, err := s.Delivery(ctx, owner, app.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("the app's own delivery = %v, want ErrNotFound", err)
	}
	if err := s.RetryDelivery(ctx, stranger, toOn.ID, T0+600); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("retry another owner's delivery = %v, want ErrNotFound", err)
	}
	if err := s.RetryDelivery(ctx, owner, toOn.ID, T0+600); err != nil {
		t.Fatal(err)
	}
	if again, err := s.Claim(ctx, T0+600, T0+700, 10); err != nil || len(again) != 1 || again[0].Key != toOn.Key || again[0].Attempts != 2 {
		t.Fatalf("claim after retrying = %+v, %v, want it again with its key", again, err)
	}
	finish(toOn, T0+700, notify.OK, notify.Delivered, 200, "", new(string))
	if c, _ := s.ChannelByID(ctx, on.ID); c.Problem != "" {
		t.Errorf("channel problem %q after a success, want it cleared", c.Problem)
	}
	if err := s.DeleteChannel(ctx, owner, on.ID); err != nil {
		t.Fatal(err)
	}
	if ds, err := s.Deliveries(ctx, owner, "", id.ID{}, id.ID{}, 10); err != nil || len(ds) != 1 || ds[0].ChannelName != "" || ds[0].Kind != "" {
		t.Errorf("deliveries after deleting the channel = %+v, %v, want it kept, with no channel name or kind", ds, err)
	}
}
