// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// Delivery is one outbox row: an alert event to notify a channel of, or the
// app itself when Channel is zero; or the app's own event, SystemEvent, to
// send to a webhook channel.
type Delivery struct {
	ID          id.ID
	Event       id.ID
	SystemEvent id.ID
	Channel     id.ID
	Key         string // the idempotency key, stable across attempts
	Attempts    int32  // with the one claimed
}

// Status is where a delivery is.
type Status string

// Delivery statuses.
const (
	Pending   Status = "pending"
	Delivered Status = "delivered"
	Failed    Status = "failed"
)

// Result is an attempt's outcome.
type Result string

// Attempt results.
const (
	OK    Result = "ok"
	Retry Result = "retry"
	Fail  Result = "failed"
)

// Attempt is one try at a delivery.
type Attempt struct {
	ID         id.ID
	Delivery   id.ID
	At         int64
	DurationMS int32
	Result     Result
	HTTPStatus int32 // 0 for none
	Error      string
}

// Finish is what an attempt leaves of a delivery.
type Finish struct {
	Attempt Attempt
	Status  Status
	NextAt  int64
	// Problem is set on the channel when the attempt failed for good, and
	// cleared when it succeeded; nil leaves it.
	Problem *string
	Channel id.ID
}

// Outbox stores the deliveries the alert engine wrote with its firings.
type Outbox interface {
	// Claim leases up to limit pending deliveries due at now until until,
	// counting the attempt, oldest first.
	Claim(ctx context.Context, now, until int64, limit int) ([]Delivery, error)
	// Finish records an attempt and what it leaves of the delivery.
	Finish(ctx context.Context, f Finish) error
	// SystemEvent returns one of the app's own events.
	SystemEvent(ctx context.Context, event id.ID) (Event, error)
}

// Messages returns the message of an alert event.
type Messages interface {
	Message(ctx context.Context, event id.ID) (Message, error)
}

// Configs returns a channel to send with.
type Configs interface {
	Config(ctx context.Context, channel id.ID) (Kind, Config, error)
}

// Metrics counts deliveries.
type Metrics interface {
	Delivered(kind Kind, result Result, took time.Duration)
}

// Dispatcher tuning.
const (
	pollEvery = time.Second
	// lease outlasts an attempt's 15 s timeout, so a claimed delivery is tried
	// again only after its dispatcher died.
	lease   = 2 * time.Minute
	workers = 8 // deliveries sent at once
	// maxAttempts is the attempt after which a delivery fails for good.
	maxAttempts   = 9
	maxRetryAfter = 6 * time.Hour
	maxError      = 512 // bytes of an error kept with an attempt
)

// delays[n] is the delay before attempt n+1.
var delays = [maxAttempts]time.Duration{
	0, 10 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute,
	30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour,
}

// ErrNoChannel is returned by Configs for a channel since deleted.
var ErrNoChannel = errors.New("the channel was deleted")

// Dispatcher sends due deliveries, retrying them on the schedule.
type Dispatcher struct {
	outbox    Outbox
	messages  Messages
	configs   Configs
	notifiers map[Kind]Notifier
	metrics   Metrics
	clock     clock.Clock
	log       *slog.Logger
	slots     chan struct{} // one per delivery being sent
	sending   sync.WaitGroup
}

// NewDispatcher returns a Dispatcher.
func NewDispatcher(outbox Outbox, messages Messages, configs Configs, notifiers []Notifier, metrics Metrics, clk clock.Clock, log *slog.Logger) *Dispatcher {
	byKind := make(map[Kind]Notifier, len(notifiers))
	for _, n := range notifiers {
		byKind[n.Kind()] = n
	}
	return &Dispatcher{outbox: outbox, messages: messages, configs: configs, notifiers: byKind, metrics: metrics, clock: clk, log: log, slots: make(chan struct{}, workers)}
}

// Run dispatches until ctx is done, then waits for the sends under way.
func (d *Dispatcher) Run(ctx context.Context) error {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	defer d.sending.Wait()
	for {
		full, err := d.dispatch(ctx)
		if err != nil && ctx.Err() == nil {
			d.log.WarnContext(ctx, "dispatch notifications", logx.KeyErr, err)
		}
		if full {
			// More may be due: claim again as soon as a send ends.
			select {
			case <-ctx.Done():
				return nil
			case d.slots <- struct{}{}:
				<-d.slots
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// dispatch claims as many due deliveries as there are free slots and starts
// sending them, so a slow receiver holds one slot and never the next claim. It
// reports whether every slot is taken.
func (d *Dispatcher) dispatch(ctx context.Context) (bool, error) {
	free := cap(d.slots) - len(d.slots)
	if free == 0 {
		return true, nil
	}
	now := d.clock.Now()
	due, err := d.outbox.Claim(ctx, now.UnixMilli(), now.Add(lease).UnixMilli(), free)
	if err != nil {
		return false, fmt.Errorf("claim deliveries: %w", err)
	}
	for _, del := range due {
		d.slots <- struct{}{}
		d.sending.Go(func() {
			defer func() { <-d.slots }()
			if err := d.outbox.Finish(ctx, d.attempt(ctx, del)); err != nil && ctx.Err() == nil {
				d.log.WarnContext(ctx, "finish a notification delivery", "delivery", del.ID, logx.KeyErr, err)
			}
		})
	}
	return len(due) == free, nil
}

func (d *Dispatcher) attempt(ctx context.Context, del Delivery) Finish {
	start := d.clock.Now()
	f := Finish{Attempt: Attempt{ID: id.New(start), Delivery: del.ID, At: start.UnixMilli()}, Channel: del.Channel}
	if del.Channel == (id.ID{}) {
		// The notification in the app is the stored event itself.
		f.Attempt.Result, f.Status = OK, Delivered
		return f
	}
	kind, r := d.send(ctx, del)
	took := d.clock.Now().Sub(start)
	f.Attempt.DurationMS = int32(min(took.Milliseconds(), 1<<31-1)) //nolint:gosec // G115: clamped
	f.Attempt.HTTPStatus = int32(r.Status)                          //nolint:gosec // G115: an HTTP status
	if r.Err != nil {
		f.Attempt.Error = truncate(r.Err.Error(), maxError)
	}
	switch {
	case r.Err == nil:
		f.Attempt.Result, f.Status = OK, Delivered
		f.Problem = new(string)
	case r.Permanent || del.Attempts >= maxAttempts:
		f.Attempt.Result, f.Status = Fail, Failed
		if r.Permanent {
			f.Problem = &f.Attempt.Error
		}
	default:
		f.Attempt.Result, f.Status = Retry, Pending
		f.NextAt = start.Add(retryDelay(del.Attempts, r.RetryAfter)).UnixMilli()
	}
	if f.Status != Pending {
		f.NextAt = start.UnixMilli()
	}
	if kind != "" {
		d.metrics.Delivered(kind, f.Attempt.Result, took)
	}
	if f.Attempt.Result != OK {
		d.log.WarnContext(ctx, "deliver a notification", "delivery", del.ID, "attempt", del.Attempts, "result", f.Attempt.Result, logx.KeyErr, f.Attempt.Error)
	}
	return f
}

func (d *Dispatcher) send(ctx context.Context, del Delivery) (Kind, SendResult) {
	kind, cfg, err := d.configs.Config(ctx, del.Channel)
	if errors.Is(err, ErrNoChannel) {
		return "", SendResult{Err: err, Permanent: true}
	}
	if err != nil {
		return "", SendResult{Err: fmt.Errorf("load the channel: %w", err)}
	}
	n := d.notifiers[kind]
	if n == nil {
		return kind, SendResult{Err: fmt.Errorf("no %s channels in this build", kind), Permanent: true}
	}
	var msg Message
	if del.SystemEvent != (id.ID{}) {
		if kind != Webhook {
			return kind, SendResult{Err: errors.New("only webhook channels take the app's events"), Permanent: true}
		}
		ev, err := d.outbox.SystemEvent(ctx, del.SystemEvent)
		if err != nil {
			return kind, SendResult{Err: fmt.Errorf("load the event: %w", err)}
		}
		msg.Event = &ev
	} else if msg, err = d.messages.Message(ctx, del.Event); err != nil {
		return kind, SendResult{Err: fmt.Errorf("load the alert event: %w", err)}
	}
	cfg.Key = del.Key
	return kind, n.Send(ctx, cfg, msg)
}

// retryDelay is the delay after attempt n failed, with ±20% jitter, or what
// the receiver asked for, capped.
func retryDelay(n int32, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return min(retryAfter, maxRetryAfter)
	}
	base := delays[min(int(n), maxAttempts-1)]
	return time.Duration(float64(base) * (0.8 + 0.4*rand.Float64())) //nolint:gosec // jitter, not a secret
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
