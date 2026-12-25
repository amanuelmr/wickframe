// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// memOutbox keeps deliveries as the store does: claiming counts an attempt
// and leases the row.
type memOutbox struct {
	mu       sync.Mutex
	rows     map[id.ID]*row
	attempts []Attempt
	problems map[id.ID]string
	events   map[id.ID]Event
}

type row struct {
	d      Delivery
	status Status
	next   int64
}

func (m *memOutbox) Claim(_ context.Context, now, until int64, limit int) ([]Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Delivery
	for _, r := range m.rows {
		if r.status == Pending && r.next <= now && len(out) < limit {
			r.d.Attempts++
			r.next = until
			out = append(out, r.d)
		}
	}
	return out, nil
}

func (m *memOutbox) Finish(_ context.Context, f Finish) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rows[f.Attempt.Delivery]
	r.status, r.next = f.Status, f.NextAt
	m.attempts = append(m.attempts, f.Attempt)
	if f.Problem != nil {
		m.problems[f.Channel] = *f.Problem
	}
	return nil
}

func (m *memOutbox) SystemEvent(_ context.Context, event id.ID) (Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.events[event], nil
}

type fixedMessages struct{}

func (fixedMessages) Message(context.Context, id.ID) (Message, error) {
	m := Message{Instrument: "fake:DEMO", Timeframe: "1m", Price: 101}
	m.Alert.Name = "above 100"
	return m, nil
}

type oneConfig struct{ kind Kind }

func (c oneConfig) Config(_ context.Context, ch id.ID) (Kind, Config, error) {
	if ch == gone {
		return "", Config{}, ErrNoChannel
	}
	return c.kind, Config{}, nil
}

var gone = id.New(time.UnixMilli(1))

// scripted answers each send with the next result.
type scripted struct {
	mu      sync.Mutex
	results []SendResult
	keys    []string
	msgs    []Message
}

func (s *scripted) Kind() Kind            { return Webhook }
func (s *scripted) Settings() []Setting   { return nil }
func (s *scripted) Validate(Config) error { return nil }
func (s *scripted) Send(_ context.Context, cfg Config, msg Message) SendResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, cfg.Key)
	s.msgs = append(s.msgs, msg)
	r := s.results[0]
	if len(s.results) > 1 {
		s.results = s.results[1:]
	}
	return r
}

type noMetrics struct{}

func (noMetrics) Delivered(Kind, Result, time.Duration) {}

func newDispatcher(out *memOutbox, n Notifier, clk clock.Clock) *Dispatcher {
	return NewDispatcher(out, fixedMessages{}, oneConfig{Webhook}, []Notifier{n}, noMetrics{}, clk, slog.New(slog.DiscardHandler))
}

func outbox(ds ...Delivery) *memOutbox {
	m := &memOutbox{rows: map[id.ID]*row{}, problems: map[id.ID]string{}, events: map[id.ID]Event{}}
	for _, d := range ds {
		m.rows[d.ID] = &row{d: d, status: Pending, next: t0.UnixMilli()}
	}
	return m
}

// run dispatches at each time, from t0.
func run(t *testing.T, d *Dispatcher, clk *clock.Fake, at ...time.Duration) {
	t.Helper()
	for _, a := range at {
		clk.Advance(t0.Add(a).Sub(clk.Now()))
		if _, err := d.dispatch(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.sending.Wait()
	}
}

func TestTheAppsOwnEventGoesOnlyToWebhooks(t *testing.T) {
	ev := Event{ID: id.New(t0), Type: SourceDown, At: t0.UnixMilli(), Source: SourceState{Slug: "binance", State: "error"}}
	for kind, want := range map[Kind]Status{Webhook: Delivered, Email: Failed} {
		del := Delivery{ID: id.New(t0), SystemEvent: ev.ID, Channel: id.New(t0), Key: "e:c"}
		out := outbox(del)
		out.events[ev.ID] = ev
		n := &scripted{results: []SendResult{{}}}
		clk := clock.NewFake(t0)
		d := NewDispatcher(out, fixedMessages{}, oneConfig{kind}, []Notifier{n, kindOf{n, Email}}, noMetrics{}, clk, slog.New(slog.DiscardHandler))
		run(t, d, clk, 0)
		if got := out.rows[del.ID].status; got != want {
			t.Errorf("%s: %s, want %s", kind, got, want)
		}
		if kind == Webhook && (len(n.msgs) != 1 || n.msgs[0].Event == nil || n.msgs[0].Event.Source.Slug != "binance") {
			t.Errorf("webhook sent %+v, want the event", n.msgs)
		}
	}
}

// kindOf is a notifier of another kind.
type kindOf struct {
	Notifier
	kind Kind
}

func (k kindOf) Kind() Kind { return k.kind }

func TestAFailingReceiverIsRetriedOnTheScheduleThenTheDeliveryFails(t *testing.T) {
	channel := id.New(t0)
	del := Delivery{ID: id.New(t0), Event: id.New(t0), Channel: channel, Key: "e:c"}
	out := outbox(del)
	n := &scripted{results: []SendResult{{Status: 503, Err: http.ErrHandlerTimeout}}}
	clk := clock.NewFake(t0)
	d := newDispatcher(out, n, clk)
	var at time.Duration
	for i := range maxAttempts {
		run(t, d, clk, at)
		next := time.UnixMilli(out.rows[del.ID].next).Sub(t0.Add(at))
		if i == maxAttempts-1 {
			break
		}
		if lo, hi := delays[i+1]*8/10, delays[i+1]*12/10; next < lo || next > hi {
			t.Fatalf("after attempt %d the next is in %s, want %s ±20%%", i+1, next, delays[i+1])
		}
		run(t, d, clk, at+next-time.Millisecond) // not yet due
		at += next
	}
	if r := out.rows[del.ID]; r.status != Failed || len(out.attempts) != maxAttempts {
		t.Fatalf("status %s after %d attempts, want failed after %d", r.status, len(out.attempts), maxAttempts)
	}
	for _, k := range n.keys {
		if k != "e:c" {
			t.Fatalf("sent with key %q, want the same key every attempt", k)
		}
	}
	if _, flagged := out.problems[channel]; flagged {
		t.Error("the channel was flagged for a receiver that was down, want it left alone")
	}
}

func TestA4xxFailsAtOnceAndFlagsTheChannelUntilASuccess(t *testing.T) {
	channel := id.New(t0)
	first, second := Delivery{ID: id.New(t0), Channel: channel, Key: "1"}, Delivery{ID: id.New(t0), Channel: channel, Key: "2"}
	out := outbox(first)
	n := &scripted{results: []SendResult{{Status: 404, Err: http.ErrNoLocation, Permanent: true}, {Status: 200}}}
	clk := clock.NewFake(t0)
	d := newDispatcher(out, n, clk)
	run(t, d, clk, 0)
	if r := out.rows[first.ID]; r.status != Failed || out.problems[channel] == "" {
		t.Fatalf("status %s, channel problem %q; want failed and flagged", r.status, out.problems[channel])
	}
	out.rows[second.ID] = &row{d: second, status: Pending, next: t0.UnixMilli()}
	run(t, d, clk, time.Second)
	if p, ok := out.problems[channel]; !ok || p != "" {
		t.Errorf("channel problem %q after a success, want it cleared", p)
	}
}

func TestRetryAfterReplacesTheScheduleUpToSixHours(t *testing.T) {
	for _, tt := range []struct {
		after, want time.Duration
	}{{90 * time.Second, 90 * time.Second}, {48 * time.Hour, 6 * time.Hour}} {
		del := Delivery{ID: id.New(t0), Channel: id.New(t0), Key: "k"}
		out := outbox(del)
		clk := clock.NewFake(t0)
		run(t, newDispatcher(out, &scripted{results: []SendResult{{Status: 429, Err: http.ErrNoLocation, RetryAfter: tt.after}}}, clk), clk, 0)
		if got := time.UnixMilli(out.rows[del.ID].next).Sub(t0); got != tt.want {
			t.Errorf("Retry-After %s: next in %s, want %s", tt.after, got, tt.want)
		}
	}
}

func TestTheAppsOwnDeliveryAndADeletedChannelsAreFinishedAtOnce(t *testing.T) {
	app, deleted := Delivery{ID: id.New(t0), Key: "e:app"}, Delivery{ID: id.New(t0), Channel: gone, Key: "e:gone"}
	out := outbox(app, deleted)
	n := &scripted{results: []SendResult{{Status: 200}}}
	clk := clock.NewFake(t0)
	run(t, newDispatcher(out, n, clk), clk, 0)
	if out.rows[app.ID].status != Delivered || out.rows[deleted.ID].status != Failed || len(n.keys) != 0 {
		t.Errorf("app %s, deleted channel %s, %d sends; want delivered, failed and none sent",
			out.rows[app.ID].status, out.rows[deleted.ID].status, len(n.keys))
	}
}

// hanging holds the send of one key until release is closed.
type hanging struct {
	scripted
	key     string
	release chan struct{}
}

func (h *hanging) Send(ctx context.Context, cfg Config, m Message) SendResult {
	if cfg.Key == h.key {
		<-h.release
	}
	return h.scripted.Send(ctx, cfg, m)
}

func TestAHangingReceiverHoldsBackNeitherItsBatchNorTheNextClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		del := func(key string) Delivery {
			return Delivery{ID: id.New(t0), Event: id.New(t0), Channel: id.New(t0), Key: key}
		}
		slow, fast, later := del("slow"), del("fast"), del("later")
		out := outbox(slow, fast)
		n := &hanging{scripted: scripted{results: []SendResult{{Status: 200}}}, key: "slow", release: make(chan struct{})}
		d := newDispatcher(out, n, clock.NewFake(t0))
		status := func(d Delivery) Status {
			out.mu.Lock()
			defer out.mu.Unlock()
			return out.rows[d.ID].status
		}

		if _, err := d.dispatch(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if status(fast) != Delivered || status(slow) != Pending {
			t.Fatalf("while one send hangs: fast %s, slow %s; want fast delivered", status(fast), status(slow))
		}
		out.mu.Lock()
		out.rows[later.ID] = &row{d: later, status: Pending, next: t0.UnixMilli()}
		out.mu.Unlock()
		if _, err := d.dispatch(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if status(later) != Delivered {
			t.Fatalf("a delivery due while one send hangs is %s, want delivered", status(later))
		}
		close(n.release)
		d.sending.Wait()
		if status(slow) != Delivered {
			t.Errorf("the slow delivery is %s once released, want delivered", status(slow))
		}
	})
}
