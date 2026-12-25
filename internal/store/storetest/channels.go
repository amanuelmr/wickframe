// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// TestChannels runs the channel contract of notify.Repository, and how alerts
// keep their channels. newStore must return an empty, migrated store each
// time it is called.
func TestChannels(t *testing.T, newStore func(t *testing.T) OutboxStore) {
	owner, stranger := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0))

	t.Run("round trips, lists an owner's oldest first and hides others'", func(t *testing.T) {
		s := newStore(t)
		a, b, theirs := newChannel(owner, "a", true, T0+1), newChannel(owner, "b", false, T0+2), newChannel(stranger, "c", true, T0+3)
		b.Settings = map[string]string{}
		for _, c := range []notify.Channel{a, b, theirs} {
			if err := s.CreateChannel(t.Context(), c); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := s.Channel(t.Context(), owner, a.ID); err != nil || !cmp.Equal(got, a) {
			t.Errorf("Channel = %+v, %v; diff %s", got, err, cmp.Diff(a, got))
		}
		if got, err := s.ChannelByID(t.Context(), theirs.ID); err != nil || got.Owner != stranger {
			t.Errorf("ChannelByID = %+v, %v", got, err)
		}
		if _, err := s.Channel(t.Context(), owner, theirs.ID); !errors.Is(err, notify.ErrNotFound) {
			t.Errorf("another owner's channel = %v, want ErrNotFound", err)
		}
		if _, err := s.ChannelByID(t.Context(), id.New(time.UnixMilli(T0+9))); !errors.Is(err, notify.ErrNotFound) {
			t.Errorf("an unknown channel = %v, want ErrNotFound", err)
		}
		if got, err := s.Channels(t.Context(), owner); err != nil || len(got) != 2 || got[0].ID != a.ID || got[1].ID != b.ID {
			t.Errorf("Channels = %+v, %v, want a then b", got, err)
		}
	})

	t.Run("updates at the expected version only", func(t *testing.T) {
		s := newStore(t)
		c := newChannel(owner, "a", true, T0+1)
		if err := s.CreateChannel(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		next := c
		next.Name, next.Settings, next.Secrets, next.Enabled, next.Version, next.UpdatedAt = "b", map[string]string{"url": "receiver-b"}, "v1:other", false, 2, T0+5
		if err := s.UpdateChannel(t.Context(), next, 1); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Channel(t.Context(), owner, c.ID); !cmp.Equal(got, next) {
			t.Errorf("after update: %s", cmp.Diff(next, got))
		}
		if err := s.UpdateChannel(t.Context(), next, 1); !errors.Is(err, notify.ErrVersionMismatch) {
			t.Errorf("update at a stale version = %v, want ErrVersionMismatch", err)
		}
		theirs := next
		theirs.Owner = stranger
		if err := s.UpdateChannel(t.Context(), theirs, 2); !errors.Is(err, notify.ErrNotFound) {
			t.Errorf("update another owner's = %v, want ErrNotFound", err)
		}
		if err := s.DeleteChannel(t.Context(), stranger, c.ID); !errors.Is(err, notify.ErrNotFound) {
			t.Errorf("delete another owner's = %v, want ErrNotFound", err)
		}
	})

	t.Run("alerts keep their owner's channels, and lose a deleted one", func(t *testing.T) {
		s := newStore(t)
		a, b, theirs := newChannel(owner, "a", true, T0+1), newChannel(owner, "b", true, T0+2), newChannel(stranger, "c", true, T0+3)
		for _, c := range []notify.Channel{a, b, theirs} {
			if err := s.CreateChannel(t.Context(), c); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.CreateAlert(t.Context(), owner, priceAlert(T0+4, theirs.ID)); !errors.Is(err, alert.ErrUnknownChannel) {
			t.Fatalf("an alert on another owner's channel = %v, want ErrUnknownChannel", err)
		}
		if got, _ := s.Alerts(t.Context(), owner, id.ID{}, 10); len(got) != 0 {
			t.Fatalf("alerts after a refused create = %+v, want none", got)
		}
		al := priceAlert(T0+5, sortIDs(a.ID, b.ID)...)
		if err := s.CreateAlert(t.Context(), owner, al); err != nil {
			t.Fatal(err)
		}
		want := sortIDs(a.ID, b.ID)
		if got, err := s.Alert(t.Context(), owner, al.ID); err != nil || !cmp.Equal(got.Channels, want) || got.Message != al.Message {
			t.Errorf("Alert channels %v, message %q, %v; want %v and %q", got.Channels, got.Message, err, want, al.Message)
		}
		if got, _ := s.Alerts(t.Context(), owner, id.ID{}, 10); len(got) != 1 || !cmp.Equal(got[0].Channels, want) {
			t.Errorf("Alerts = %+v, want the alert with both channels", got)
		}
		if got, _ := s.Enabled(t.Context()); len(got) != 1 || !cmp.Equal(got[0].Channels, want) {
			t.Errorf("Enabled = %+v, want the alert with both channels", got)
		}
		upd := al
		upd.Channels, upd.Version = []id.ID{b.ID, theirs.ID}, 2
		if err := s.UpdateAlert(t.Context(), owner, upd, 1, false); !errors.Is(err, alert.ErrUnknownChannel) {
			t.Fatalf("update onto another owner's channel = %v, want ErrUnknownChannel", err)
		}
		if got, _ := s.Alert(t.Context(), owner, al.ID); got.Version != 1 || !cmp.Equal(got.Channels, want) {
			t.Errorf("after a refused update: version %d, channels %v; want it unchanged", got.Version, got.Channels)
		}
		upd.Channels = []id.ID{b.ID}
		if err := s.UpdateAlert(t.Context(), owner, upd, 1, false); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.OwnedAlert(t.Context(), al.ID); !cmp.Equal(got.Channels, []id.ID{b.ID}) {
			t.Errorf("OwnedAlert channels after update %v, want just b", got.Channels)
		}
		if err := s.DeleteChannel(t.Context(), owner, b.ID); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Alert(t.Context(), owner, al.ID); len(got.Channels) != 0 {
			t.Errorf("channels after deleting b: %v, want none", got.Channels)
		}
	})
}
