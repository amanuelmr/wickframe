// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// sourceCheck is how often source states are sampled for source.down and
// source.up; a stream that reconnects between samples sends neither.
const sourceCheck = 15 * time.Second

// sourceSettled is how long a source that was down stays connected before
// source.up, so a flapping one sends one down and up per outage, not a pair
// per sample.
const sourceSettled = time.Minute

type watchedSources interface {
	Sources(ctx context.Context) ([]marketdata.Source, error)
	Status(slug string) marketdata.SourceStatus
}

type emitter interface {
	Emit(ctx context.Context, ev notify.Event) error
}

// sourceWatch emits source.down when an enabled source fails or its streams
// keep failing, and source.up once it has stayed connected for sourceSettled.
type sourceWatch struct {
	sources watchedSources
	events  emitter
	clk     clock.Clock
	log     *slog.Logger
	down    map[string]bool
	upSince map[string]time.Time // when a down source was first seen connected again
}

func (w *sourceWatch) Run(ctx context.Context) error {
	t := time.NewTicker(sourceCheck)
	defer t.Stop()
	for {
		w.check(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (w *sourceWatch) check(ctx context.Context) {
	all, err := w.sources.Sources(ctx)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("list sources for their events", logx.KeyErr, err)
		}
		return
	}
	seen := make(map[string]bool, len(all))
	for _, src := range all {
		seen[src.Slug] = true
		st := w.sources.Status(src.Slug)
		down := st.State == marketdata.SourceFailed || st.State == marketdata.SourceConnecting && st.LastError != ""
		if st.State != marketdata.SourceConnected {
			delete(w.upSince, src.Slug)
		} else if _, ok := w.upSince[src.Slug]; !ok && w.down[src.Slug] {
			w.upSince[src.Slug] = w.clk.Now()
		}
		typ := notify.SourceDown
		switch {
		case down && !w.down[src.Slug]:
		case st.State == marketdata.SourceConnected && w.down[src.Slug] && w.clk.Now().Sub(w.upSince[src.Slug]) >= sourceSettled:
			typ = notify.SourceUp
		default:
			if st.State == marketdata.SourceDisabled {
				delete(w.down, src.Slug)
			}
			continue
		}
		ev := notify.Event{Type: typ, Source: notify.SourceState{Slug: src.Slug, Name: src.Name, Connector: src.Connector, State: string(st.State), Error: st.LastError}}
		if err := w.events.Emit(ctx, ev); err != nil {
			w.log.Warn("emit a source event", "source", src.Slug, logx.KeyErr, err)
			continue
		}
		w.down[src.Slug] = down
		delete(w.upSince, src.Slug)
	}
	for slug := range w.down {
		if !seen[slug] {
			delete(w.down, slug)
			delete(w.upSince, slug)
		}
	}
}
