// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

type memOutbox struct{ pending []Delivery }

func (m *memOutbox) Due(context.Context, int64, int) ([]Delivery, error) {
	return slices.Clone(m.pending), nil
}

func (m *memOutbox) Delivered(_ context.Context, d id.ID, _ int64) error {
	m.pending = slices.DeleteFunc(m.pending, func(x Delivery) bool { return x.ID == d })
	return nil
}

type flakySender struct {
	sent  []string
	fails map[string]int
}

func (f *flakySender) Send(_ context.Context, d Delivery) error {
	if f.fails[d.Key] > 0 {
		f.fails[d.Key]--
		return errors.New("the receiver is down")
	}
	f.sent = append(f.sent, d.Key)
	return nil
}

func TestADeliveryThatFailsStaysPendingAndIsSentOnceLater(t *testing.T) {
	now := time.UnixMilli(1_767_225_600_000)
	out := &memOutbox{pending: []Delivery{{ID: id.New(now), Key: "a"}, {ID: id.New(now), Key: "b"}}}
	s := &flakySender{fails: map[string]int{"b": 1}}
	d := NewDispatcher(out, s, clock.NewFake(now), slog.New(slog.DiscardHandler))
	for range 3 {
		if err := d.Dispatch(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(s.sent, []string{"a", "b"}) || len(out.pending) != 0 {
		t.Errorf("sent %q with %d pending, want a then b, each once, and none left", s.sent, len(out.pending))
	}
}
