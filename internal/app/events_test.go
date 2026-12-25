// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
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

func TestASourceEmitsDownOnceThenUpWhenConnectedAgain(t *testing.T) {
	src := fakeSources{}
	got := &recordedEvents{}
	w := &sourceWatch{sources: src, events: got, log: slog.New(slog.DiscardHandler), down: map[string]bool{}}
	for _, step := range []struct {
		status marketdata.SourceStatus
		fail   bool
	}{
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnected}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting, LastError: "HTTP 503"}, fail: true},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting, LastError: "HTTP 503"}},
		{status: marketdata.SourceStatus{State: marketdata.SourceFailed, LastError: "HTTP 451"}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnecting}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnected}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnected}},
		{status: marketdata.SourceStatus{State: marketdata.SourceFailed, LastError: "HTTP 451"}},
		{status: marketdata.SourceStatus{State: marketdata.SourceDisabled}},
		{status: marketdata.SourceStatus{State: marketdata.SourceConnected}},
	} {
		src["binance"], got.fail = step.status, step.fail
		w.check(t.Context())
	}
	want := []string{"source.down connecting HTTP 503", "source.up connected ", "source.down error HTTP 451"}
	if !slices.Equal(got.types, want) {
		t.Errorf("events %q, want %q: down when its streams keep failing (retried when emitting fails), not again while down, up once connected, and none when disabled or merely starting", got.types, want)
	}
}
