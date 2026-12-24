// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// Delivery is one outbox row: an alert event to notify of (07-alerts §3).
type Delivery struct {
	ID       id.ID
	Event    id.ID
	Key      string // the idempotency key, stable across attempts
	Attempts int32
}

// Outbox stores the deliveries the alert engine wrote with its firings.
type Outbox interface {
	// Due returns up to limit pending deliveries due at now, oldest first.
	Due(ctx context.Context, now int64, limit int) ([]Delivery, error)
	// Delivered marks a delivery done.
	Delivered(ctx context.Context, d id.ID, at int64) error
}

// Sender delivers one notification.
type Sender interface {
	Send(ctx context.Context, d Delivery) error
}

// AppSender delivers a notification in the app itself, which is the event
// stored with the firing: there is nothing more to send.
type AppSender struct{}

// Send implements Sender.
func (AppSender) Send(context.Context, Delivery) error { return nil }

// Dispatcher tuning.
const (
	pollEvery = time.Second
	batch     = 100
)

// Dispatcher hands due deliveries to a sender. A delivery the sender fails
// stays pending and is tried again.
type Dispatcher struct {
	outbox Outbox
	sender Sender
	clock  clock.Clock
	log    *slog.Logger
}

// NewDispatcher returns a Dispatcher.
func NewDispatcher(outbox Outbox, sender Sender, clk clock.Clock, log *slog.Logger) *Dispatcher {
	return &Dispatcher{outbox: outbox, sender: sender, clock: clk, log: log}
}

// Run dispatches until ctx is done.
func (d *Dispatcher) Run(ctx context.Context) error {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		if err := d.Dispatch(ctx); err != nil && ctx.Err() == nil {
			d.log.WarnContext(ctx, "dispatch notifications", logx.KeyErr, err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Dispatch delivers what is due now.
func (d *Dispatcher) Dispatch(ctx context.Context) error {
	due, err := d.outbox.Due(ctx, d.clock.Now().UnixMilli(), batch)
	if err != nil {
		return fmt.Errorf("due deliveries: %w", err)
	}
	for _, del := range due {
		if err := d.sender.Send(ctx, del); err != nil {
			d.log.WarnContext(ctx, "deliver a notification", "delivery", del.ID, logx.KeyErr, err)
			continue
		}
		if err := d.outbox.Delivered(ctx, del.ID, d.clock.Now().UnixMilli()); err != nil {
			return fmt.Errorf("delivered %s: %w", del.ID, err)
		}
	}
	return nil
}
