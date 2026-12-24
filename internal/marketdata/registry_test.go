// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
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
	r := marketdata.NewRegistry(t.Context(), build, newMemStore(), sinkFunc(func(marketdata.CandleUpdate) {}), statuses, clock.System{}, slog.New(slog.DiscardHandler))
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
		r.Apply(stubSource)
		if !waitFor(func() bool { return len(stub.started()) > 0 }) {
			t.Fatal("the source's stream did not start")
		}
		off := stubSource
		off.Enabled = false
		r.Apply(off)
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
		r.Apply(stubSource)
		release := r.Acquire(instA, marketdata.TF1m)
		expectEvents(t, stub, "enabled", "start A/1m")

		off := stubSource
		off.Enabled = false
		r.Apply(off)
		expectEvents(t, stub, "disabled", "end A/1m")
		if st, err := sub.Next(t.Context()); err != nil || st != marketdata.StreamDisabled {
			t.Errorf("series status after disabling = %v, %v; want disabled", st, err)
		}
		if got := r.Status("stub"); got.State != marketdata.SourceDisabled || r.Connector("stub") != nil {
			t.Errorf("disabled source: %+v, connector %v; want disabled with none", got, r.Connector("stub"))
		}

		r.Apply(stubSource)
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
		r.Apply(stubSource)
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
		r.Apply(marketdata.Source{Connector: "gone", Slug: "old", Enabled: true})
		r.Apply(stubSource)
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

// buildingRegistry returns a Registry, not running, whose sources build stub,
// and the settings of each source it built.
func buildingRegistry(stub *streamStub) (*marketdata.Registry, *[]string) {
	var built []string
	build := func(s marketdata.Source) (marketdata.Connector, error) {
		built = append(built, string(s.Settings))
		return stub, nil
	}
	return marketdata.NewRegistry(context.Background(), build, newMemStore(), sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler)), &built
}

func TestRegistryKeepsTheNewerVersionWhenAnOlderOneIsAppliedAfterIt(t *testing.T) {
	r, built := buildingRegistry(&streamStub{})
	v2, v3 := stubSource, stubSource
	v2.Version, v2.Settings = 2, []byte(`{"n":"2"}`)
	v3.Version, v3.Settings = 3, []byte(`{"n":"3"}`)
	r.Apply(v3)
	r.Apply(v2)
	if diff := cmp.Diff([]string{`{"n":"3"}`}, *built); diff != "" || r.Connector("stub") == nil {
		t.Errorf("built (-want +got):\n%s running: %v", diff, r.Connector("stub") != nil)
	}
	r.Remove("stub")
	reused := v2
	reused.Version = 1
	r.Apply(reused)
	if r.Connector("stub") == nil {
		t.Error("a new source taking a deleted source's slug did not start")
	}
}

func TestRegistryKeepsASourceRunningWhenOnlyItsNameChanges(t *testing.T) {
	r, built := buildingRegistry(&streamStub{})
	v1 := stubSource
	v1.Version, v1.Name, v1.Settings = 1, "Stub", []byte(`{}`)
	r.Apply(v1)
	running := r.Connector("stub")
	v2 := v1
	v2.Version, v2.Name = 2, "Renamed"
	r.Apply(v2)
	stale := v1
	stale.Settings = []byte(`{"n":"1"}`)
	r.Apply(stale)
	if len(*built) != 1 || r.Connector("stub") != running {
		t.Errorf("built %q, connector kept: %v; want one build, kept, and the stale version ignored", *built, r.Connector("stub") == running)
	}
}

// blockedCatalogue is a connector whose Instruments waits for release, and
// fails once its ctx is done.
type blockedCatalogue struct {
	*streamStub
	release chan struct{}
}

func (c blockedCatalogue) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	select {
	case <-c.release:
		if ctx.Err() != nil {
			return nil, fmt.Errorf("instruments: %w", ctx.Err())
		}
		return c.streamStub.Instruments(ctx)
	case <-ctx.Done():
		return nil, fmt.Errorf("instruments: %w", ctx.Err())
	}
}

func TestRegistryStoresASourcesInstrumentsBeforeApplyReturns(t *testing.T) {
	store := newMemStore()
	stub := &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}
	build := func(marketdata.Source) (marketdata.Connector, error) { return stub, nil }
	r := marketdata.NewRegistry(t.Context(), build, store, sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler))
	r.Apply(stubSource)
	if _, err := store.Instrument(t.Context(), "stub", "A"); err != nil {
		t.Errorf("instrument after Apply: %v", err)
	}
}

func TestRegistryEndsACatalogueSyncWhenTheServerStops(t *testing.T) {
	stub := &streamStub{stubConnector: stubConnector{native: []marketdata.Timeframe{marketdata.TF1m}}}
	build := func(marketdata.Source) (marketdata.Connector, error) {
		return blockedCatalogue{stub, make(chan struct{})}, nil
	}
	life, stop := context.WithCancel(t.Context())
	r := marketdata.NewRegistry(life, build, newMemStore(), sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler))
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Apply(stubSource)
	}()
	if !waitFor(func() bool { return r.Status("stub").State == marketdata.SourceConnecting }) {
		t.Fatal("the catalogue sync did not start")
	}
	stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Apply still syncing a second after the server stopped")
	}
}

func TestRegistryAppliesASourceWhileAnotherSyncsItsCatalogue(t *testing.T) {
	stub := &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}
	slow := blockedCatalogue{stub, make(chan struct{})}
	build := func(s marketdata.Source) (marketdata.Connector, error) {
		if s.Slug == "slow" {
			return slow, nil
		}
		return stub, nil
	}
	r := marketdata.NewRegistry(t.Context(), build, newMemStore(), sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler))
	go r.Apply(marketdata.Source{Connector: "stub", Slug: "slow", Enabled: true})
	defer waitFor(func() bool { return r.Connector("slow") != nil })
	defer close(slow.release)
	if !waitFor(func() bool { return r.Status("slow").State == marketdata.SourceConnecting }) {
		t.Fatalf("status while syncing = %+v, want connecting", r.Status("slow"))
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Apply(stubSource)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Apply waited for another source's catalogue")
	}
}

// flakyCatalogue fails its first fails catalogue syncs; with block set, every
// sync after the first waits for its context to end.
type flakyCatalogue struct {
	*streamStub
	fails int
	block bool

	mu    sync.Mutex
	calls int
}

func (c *flakyCatalogue) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	c.mu.Lock()
	c.calls++
	n := c.calls
	c.mu.Unlock()
	if c.block && n > 1 {
		<-ctx.Done()
		return nil, fmt.Errorf("instruments: %w", ctx.Err())
	}
	if n <= c.fails {
		return nil, errors.New("catalogue unreachable")
	}
	return c.streamStub.Instruments(ctx)
}

func (c *flakyCatalogue) syncs() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// runFlaky runs a Registry whose sources all build c, stopped when the test
// ends, and returns it with its instrument store.
func runFlaky(t *testing.T, c *flakyCatalogue) (*marketdata.Registry, *memStore) {
	t.Helper()
	store := newMemStore()
	r := marketdata.NewRegistry(t.Context(), func(marketdata.Source) (marketdata.Connector, error) { return c, nil }, store,
		sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler))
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
	return r, store
}

func TestRegistryReportsAFailedCatalogueSyncAndRetriesItUntilItSucceeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &flakyCatalogue{streamStub: &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}, fails: 2}
		r, store := runFlaky(t, c)
		r.Apply(stubSource)
		synctest.Wait()
		for i, within := range []time.Duration{30 * time.Second, time.Minute} {
			got := r.Status("stub")
			if got.State != marketdata.SourceFailed || got.LastError != "sync stub catalogue: catalogue unreachable" ||
				got.RetryAt.Before(time.Now()) || got.RetryAt.After(time.Now().Add(within)) {
				t.Fatalf("after %d failed syncs: %+v, want an error retrying within %v", i+1, got, within)
			}
			time.Sleep(time.Until(got.RetryAt) + time.Millisecond)
			synctest.Wait()
		}
		if got := r.Status("stub"); got != (marketdata.SourceStatus{State: marketdata.SourceConnected}) {
			t.Errorf("after the sync succeeded: %+v, want connected", got)
		}
		if _, err := store.Instrument(t.Context(), "stub", "A"); err != nil {
			t.Errorf("instrument after the sync succeeded: %v", err)
		}
	})
}

func TestRegistryEndsACatalogueRetryWhenTheSourceIsDisabledOrDeleted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &flakyCatalogue{streamStub: &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}, native: []marketdata.Timeframe{marketdata.TF1m}}}, fails: 1, block: true}
		r, store := runFlaky(t, c)
		r.Apply(stubSource)
		synctest.Wait()
		time.Sleep(time.Until(r.Status("stub").RetryAt) + time.Millisecond)
		synctest.Wait()
		if c.syncs() != 2 {
			t.Fatalf("syncs = %d, want the retry in flight", c.syncs())
		}
		disabled := stubSource
		disabled.Enabled, disabled.Version = false, 1
		r.Apply(disabled)
		if got := r.Status("stub"); got != (marketdata.SourceStatus{State: marketdata.SourceDisabled}) {
			t.Errorf("after disabling: %+v, want disabled", got)
		}
		r.Remove("stub")
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := r.Status("stub"); got != (marketdata.SourceStatus{State: marketdata.SourceDisabled}) {
			t.Errorf("an hour after deleting: %+v, want disabled", got)
		}
		if c.syncs() != 2 {
			t.Errorf("syncs = %d an hour after deleting, want no more than the 2 before", c.syncs())
		}
		if _, err := store.Instrument(t.Context(), "stub", "A"); err == nil {
			t.Error("the cancelled retry stored the catalogue")
		}
	})
}
