// SPDX-License-Identifier: AGPL-3.0-only

package alert

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// Reconciler runs Reconcile at start for every enabled alert, and for an
// owner whenever told their alerts may have drifted from their drawings,
// trying again with backoff until it succeeds.
type Reconciler struct {
	svc      *Service
	drawings Drawings
	log      *slog.Logger

	mu     sync.Mutex
	owners map[id.ID]bool
	wake   chan struct{}
}

// NewReconciler returns a Reconciler.
func NewReconciler(svc *Service, d Drawings, log *slog.Logger) *Reconciler {
	return &Reconciler{svc: svc, drawings: d, log: log, owners: map[id.ID]bool{}, wake: make(chan struct{}, 1)}
}

// Owner asks for an owner's alerts to be reconciled, as after a failed Redraw.
func (r *Reconciler) Owner(owner id.ID) {
	r.mu.Lock()
	r.owners[owner] = true
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run reconciles until ctx ends.
func (r *Reconciler) Run(ctx context.Context) error {
	pending := map[id.ID]bool{{}: true} // the zero owner: every enabled alert
	delay := time.Second
	for {
		r.mu.Lock()
		for o := range r.owners {
			pending[o] = true
		}
		clear(r.owners)
		r.mu.Unlock()
		for o := range pending {
			if err := r.svc.Reconcile(ctx, r.drawings, o); err != nil {
				r.log.ErrorContext(ctx, "reconcile alerts with their drawings; trying again", "in", delay.String(), logx.KeyErr, err)
				continue
			}
			delete(pending, o)
		}
		var retry <-chan time.Time
		if len(pending) > 0 {
			t := time.NewTimer(delay)
			retry, delay = t.C, min(2*delay, maxRestart)
		} else {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
		case <-retry:
		}
	}
}
