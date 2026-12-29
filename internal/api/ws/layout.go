// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"context"
	"errors"
	"sync"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

type layoutSubscribed struct {
	Type string `json:"type"`
	Sub  string `json:"sub"`
}

type layoutChanged struct {
	Type       string `json:"type"`
	Sub        string `json:"sub"`
	What       string `json:"what"`
	Instrument string `json:"instrument,omitempty"`
}

// subscribeLayout tells the client of each change to a layout, its drawings
// or who may see it, while the connection's user may see it. Their access
// is checked again on each change, so a share revoked or a layout deleted
// ends the subscription at once with a not_found error, and so is their
// sign-in, which signOut ends the connection for.
func (g *Gateway) subscribeLayout(ctx context.Context, c *websocket.Conn, m clientMessage,
	writers *sync.WaitGroup, reject func(code, message string), signOut func(),
) (func(), error) {
	lid, err := id.Parse(m.Layout)
	if err != nil {
		reject("invalid_message", "layout must be a layout id")
		return nil, nil //nolint:nilerr // refused, not failed
	}
	// Subscribed before the check, so a change in between is not missed.
	s := g.cfg.Layouts.SubscribeLossless(workspace.Topic(workspace.KindLayout, lid))
	if ok, err := g.cfg.MaySee(ctx, lid); err != nil || !ok {
		s.Close()
		if err == nil {
			reject("not_found", "no layout "+m.Layout)
		}
		return nil, err
	}
	subCtx, stop := context.WithCancel(ctx)
	if g.send(ctx, c, layoutSubscribed{"subscribed", m.Sub}) != nil {
		stop()
		s.Close()
		return nil, nil //nolint:nilerr // the connection failed, which ends its read loop
	}
	writers.Go(func() {
		defer s.Close()
		for {
			e, err := s.Next(subCtx)
			if errors.Is(err, bus.ErrLagging) {
				_ = c.Close(websocket.StatusTryAgainLater, "client fell behind")
			}
			if err != nil {
				return
			}
			if g.cfg.SignedIn != nil {
				if in, err := g.cfg.SignedIn(subCtx); err == nil && !in {
					signOut()
					return
				}
			}
			ok, err := g.cfg.MaySee(subCtx, lid)
			if err != nil {
				if subCtx.Err() == nil {
					_ = c.Close(websocket.StatusInternalError, "could not read who may see the layout")
				}
				return
			}
			if !ok || e.What == "deleted" {
				_ = g.send(ctx, c, problem{"error", "", m.Sub, "not_found", "the layout was deleted or is no longer shared with you"})
				return
			}
			if g.send(ctx, c, layoutChanged{"layout", m.Sub, e.What, e.Instrument}) != nil {
				return
			}
		}
	})
	return stop, nil
}
