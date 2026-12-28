// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// TestSystemEvents checks that the app's own events reach the enabled
// webhooks that subscribe to them, whoever owns them, through the outbox, and
// that their deliveries are their channel owner's.
func TestSystemEvents(t *testing.T, newStore func(t *testing.T) OutboxStore) {
	s := newStore(t)
	ctx := t.Context()
	admin, other := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0))
	sub := newChannel(admin, "subscribed", true, T0+1)
	sub.Settings["events"] = "source.down, source.up"
	upOnly := newChannel(other, "up only", true, T0+2)
	upOnly.Settings["events"] = "source.up"
	off := newChannel(admin, "off", false, T0+3)
	off.Settings["events"] = "source.down"
	none := newChannel(admin, "none", true, T0+4)
	email := newChannel(admin, "email", true, T0+5)
	email.Kind, email.Settings["events"] = notify.Email, "source.down"
	for _, c := range []notify.Channel{sub, upOnly, off, none, email} {
		if err := s.CreateChannel(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := secret.NewKeyring(secret.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	svc := notify.NewChannelService(s, keys, nil, clock.NewFake(time.UnixMilli(T0+10)), slog.New(slog.DiscardHandler))
	src := notify.SourceState{Slug: "binance", Name: "Binance", Connector: "binance", State: "error", Error: "HTTP 451"}
	if err := svc.Emit(ctx, notify.Event{Type: notify.SourceDown, Source: src}); err != nil {
		t.Fatal(err)
	}

	claimed, err := s.Claim(ctx, T0+10, T0+100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].Channel != sub.ID || claimed[0].SystemEvent == (id.ID{}) || claimed[0].Event != (id.ID{}) {
		t.Fatalf("claimed %+v, want one delivery of the event to the enabled webhook subscribed to it", claimed)
	}
	ev, err := s.SystemEvent(ctx, claimed[0].SystemEvent)
	if err != nil || ev.Type != notify.SourceDown || ev.At != T0+10 || ev.Source != src {
		t.Fatalf("event = %+v, %v, want source.down of binance at its time", ev, err)
	}
	if want := ev.ID.String() + ":" + sub.ID.String(); claimed[0].Key != want {
		t.Errorf("key %q, want %q", claimed[0].Key, want)
	}

	d := claimed[0]
	f := notify.Finish{Attempt: notify.Attempt{ID: id.New(time.UnixMilli(T0 + 20)), Delivery: d.ID, At: T0 + 20, Result: notify.Fail, HTTPStatus: 404}, Status: notify.Failed, NextAt: T0 + 20, Channel: d.Channel}
	if err := s.Finish(ctx, f); err != nil {
		t.Fatal(err)
	}
	ds, err := s.Deliveries(ctx, admin, "", id.ID{}, id.ID{}, 10)
	if err != nil || len(ds) != 1 || ds[0].ID != d.ID || ds[0].Type != notify.SourceDown || ds[0].Event != ev.ID || ds[0].Alert != (id.ID{}) || ds[0].ChannelName != "subscribed" {
		t.Fatalf("the owner's deliveries = %+v, %v, want the event's", ds, err)
	}
	if got, _, err := s.Delivery(ctx, admin, d.ID); err != nil || got.Type != notify.SourceDown {
		t.Errorf("delivery = %+v, %v", got, err)
	}
	if ds, err := s.Deliveries(ctx, other, "", id.ID{}, id.ID{}, 10); err != nil || len(ds) != 0 {
		t.Errorf("another owner's deliveries = %+v, %v, want none", ds, err)
	}
	if err := s.RetryDelivery(ctx, other, d.ID, T0+30); err == nil {
		t.Error("another owner retried the delivery")
	}
	if err := s.RetryDelivery(ctx, admin, d.ID, T0+30); err != nil {
		t.Errorf("retry = %v", err)
	}
	if again, err := s.Claim(ctx, T0+30, T0+100, 10); err != nil || len(again) != 1 || again[0].ID != d.ID {
		t.Errorf("claim after the retry = %+v, %v, want the delivery", again, err)
	}

	if err := svc.Emit(ctx, notify.Event{Type: notify.SourceUp, Source: src}); err != nil {
		t.Fatal(err)
	}
	ups, err := s.Claim(ctx, T0+99, T0+300, 10) // within the retried delivery's lease
	if err != nil || len(ups) != 2 {
		t.Fatalf("claimed %+v, %v, want source.up to both webhooks subscribed to it", ups, err)
	}

	auth := notify.Event{ID: id.New(time.UnixMilli(T0 + 40)), Type: notify.AuthPrefix + "sign_in", At: T0 + 40, Auth: &notify.AuthEvent{User: admin.String(), Action: "sign_in", Outcome: "success", IP: "192.0.2.1", Detail: map[string]string{"method": "passkey"}}}
	if err := s.AddSystemEvent(ctx, auth, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SystemEvent(ctx, auth.ID); err != nil || !cmp.Equal(got, auth) {
		t.Errorf("auth event = %+v, %v, want %+v", got, err, auth)
	}
}
