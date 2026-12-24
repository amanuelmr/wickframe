// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

var stubSource = marketdata.Source{Connector: "stub", Slug: "stub", Enabled: true}

// runRegistry runs a Registry whose sources all build stub, stopped when the
// test ends.
func runRegistry(t *testing.T, stub *streamStub, statuses *bus.Hub[marketdata.StreamState]) *marketdata.Registry {
	t.Helper()
	build := func(s marketdata.Source) (marketdata.Connector, error) {
		if s.Connector != "stub" {
			return nil, errors.New("unknown connector " + s.Connector)
		}
		return stub, nil
	}
	r := marketdata.NewRegistry(build, newMemStore(), sinkFunc(func(marketdata.CandleUpdate) {}), statuses, clock.System{}, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return r
}

func TestRegistryStopsASourceWithoutLeakingGoroutines(t *testing.T) {
	stub := &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}
	r := runRegistry(t, stub, bus.New[marketdata.StreamState]())
	release := r.Acquire(instA, marketdata.TF1m)
	defer release()
	before := runtime.NumGoroutine()
	for range 5 {
		r.Apply(t.Context(), stubSource)
		if !waitFor(func() bool { return len(stub.started()) > 0 }) {
			t.Fatal("the source's stream did not start")
		}
		off := stubSource
		off.Enabled = false
		r.Apply(t.Context(), off)
	}
	waitFor(func() bool { return runtime.NumGoroutine() <= before })
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("%d goroutines after stopping the source, %d before starting it", n, before)
	}
}

// waitFor waits up to a second for ok, and reports whether it came.
func waitFor(ok func() bool) bool {
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

// started takes the events and returns the starts among them.
func (s *streamStub) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, e := range s.events {
		if e == "start A/1m" {
			out = append(out, e)
		}
	}
	s.events = nil
	return out
}

func TestRegistryStreamsTheSeriesInUseAgainWhenASourceIsEnabledAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}
		statuses := bus.New[marketdata.StreamState]()
		sub := statuses.SubscribeLossless(marketdata.CandleTopic(instA.ID, marketdata.TF1m))
		defer sub.Close()
		r := runRegistry(t, stub, statuses)
		r.Apply(t.Context(), stubSource)
		release := r.Acquire(instA, marketdata.TF1m)
		expectEvents(t, stub, "enabled", "start A/1m")

		off := stubSource
		off.Enabled = false
		r.Apply(t.Context(), off)
		expectEvents(t, stub, "disabled", "end A/1m")
		if st, err := sub.Next(t.Context()); err != nil || st != marketdata.StreamDisabled {
			t.Errorf("series status after disabling = %v, %v; want disabled", st, err)
		}
		if got := r.Status("stub"); got.State != marketdata.SourceDisabled || r.Connector("stub") != nil {
			t.Errorf("disabled source: %+v, connector %v; want disabled with none", got, r.Connector("stub"))
		}

		r.Apply(t.Context(), stubSource)
		expectEvents(t, stub, "enabled again", "start A/1m")
		release()
		time.Sleep(marketdata.Linger)
		expectEvents(t, stub, "released", "end A/1m")
	})
}

func TestRegistryReportsAStreamWaitingToReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}, fail: make(chan error)}
		r := runRegistry(t, stub, bus.New[marketdata.StreamState]())
		r.Apply(t.Context(), stubSource)
		r.Acquire(instA, marketdata.TF1m)
		synctest.Wait()
		if got := r.Status("stub"); got != (marketdata.SourceStatus{State: marketdata.SourceConnected}) {
			t.Errorf("streaming: %+v, want connected", got)
		}
		stub.fail <- errors.New("connection reset")
		synctest.Wait()
		got := r.Status("stub")
		if got.State != marketdata.SourceConnecting || got.LastError != "connection reset" ||
			!got.RetryAt.After(time.Now()) || got.RetryAt.After(time.Now().Add(time.Second)) {
			t.Errorf("after the stream failed: %+v, want connecting within a second, with its error", got)
		}
	})
}

func TestRegistryKeepsASourceThatCannotStartWithItsError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}
		r := runRegistry(t, stub, bus.New[marketdata.StreamState]())
		r.Apply(t.Context(), marketdata.Source{Connector: "gone", Slug: "old", Enabled: true})
		r.Apply(t.Context(), stubSource)
		r.Acquire(instA, marketdata.TF1m)
		expectEvents(t, stub, "with a broken source beside it", "start A/1m")
		want := marketdata.SourceStatus{State: marketdata.SourceFailed, LastError: "unknown connector gone"}
		if diff := cmp.Diff(want, r.Status("old")); diff != "" {
			t.Errorf("source that cannot start (-want +got):\n%s", diff)
		}
		if got := r.Slugs(); !cmp.Equal(got, []string{"stub"}) {
			t.Errorf("running sources = %v, want [stub]", got)
		}
	})
}

func TestRegistryStoresASourcesInstrumentsBeforeApplyReturns(t *testing.T) {
	store := newMemStore()
	stub := &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}
	build := func(marketdata.Source) (marketdata.Connector, error) { return stub, nil }
	r := marketdata.NewRegistry(build, store, sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler))
	r.Apply(t.Context(), stubSource)
	if _, err := store.Instrument(t.Context(), "stub", "A"); err != nil {
		t.Errorf("instrument after Apply: %v", err)
	}
}
