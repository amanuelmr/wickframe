// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

type fakeSources map[string]marketdata.SourceStatus

func (f fakeSources) Sources(context.Context) ([]marketdata.Source, error) {
	return []marketdata.Source{{Slug: "binance", Name: "Binance", Connector: "binance"}}, nil
}

func (f fakeSources) Status(slug string) marketdata.SourceStatus { return f[slug] }

type recordedEvents struct {
	types []string
	fail  bool
}

func (r *recordedEvents) Emit(_ context.Context, ev notify.Event) error {
	if r.fail {
		return errors.New("database is locked")
	}
	r.types = append(r.types, ev.Type+" "+ev.Source.State+" "+ev.Source.Error)
	return nil
}

// watch returns a watcher of src and what it emits, and a check that samples
// after another sourceCheck.
func watch(src fakeSources) (*recordedEvents, func(t *testing.T)) {
	got := &recordedEvents{}
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	w := &sourceWatch{sources: src, events: got, clk: clk, log: slog.New(slog.DiscardHandler), down: map[string]bool{}, upSince: map[string]time.Time{}}
	return got, func(t *testing.T) {
		clk.Advance(sourceCheck)
		w.check(t.Context())
	}
}

var (
	connected = marketdata.SourceStatus{State: marketdata.SourceConnected}
	failed    = marketdata.SourceStatus{State: marketdata.SourceFailed, LastError: "HTTP 451"}
)

func TestASourceEmitsDownOnceThenUpWhenConnectedAgain(t *testing.T) {
	src := fakeSources{}
	got, check := watch(src)
	for _, step := range []struct {
		status marketdata.SourceStatus
		fail   bool
	}{
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnected}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting, LastError: "HTTP 503"}, fail: true},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting, LastError: "HTTP 503"}},
		{status: failed},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting}},
		{status: connected},
		{status: connected},
		{status: connected},
		{status: connected},
		{status: connected},
		{status: connected},
		{status: failed},
		{status: marketdata.SourceStatus{State: marketdata.SourceDisabled}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnected}},
	} {
		src["binance"], got.fail = step.status, step.fail
		check(t)
	}
	want := []string{"source.down connecting HTTP 503", "source.up connected ", "source.down error HTTP 451"}
	if !slices.Equal(got.types, want) {
		t.Errorf("events %q, want %q: down when its streams keep failing (retried when emitting fails), not again while down, up once connected, and none when disabled or merely starting", got.types, want)
	}
}

func TestAFlappingSourceSendsOneDownAndOneUpPerOutage(t *testing.T) {
	src := fakeSources{}
	got, check := watch(src)
	for i := range 40 { // ten minutes flapping at every sample
		src["binance"] = connected
		if i%2 == 0 {
			src["binance"] = failed
		}
		check(t)
	}
	src["binance"] = connected
	for range 3 { // 45 s connected: not settled yet
		check(t)
	}
	src["binance"] = failed
	check(t)
	src["binance"] = connected
	for range 5 {
		check(t)
	}
	want := []string{"source.down error HTTP 451", "source.up connected "}
	if !slices.Equal(got.types, want) {
		t.Errorf("events %q, want %q: one down per outage, and up only after a minute connected without a break", got.types, want)
	}
}
