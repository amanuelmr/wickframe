// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"bytes"
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// SourceState is how a configured source is doing.
type SourceState string

// Source states.
const (
	SourceConnected  SourceState = "connected" // running, and every stream it has open is up
	SourceConnecting SourceState = "connecting"
	SourceFailed     SourceState = "error" // enabled, but it could not start or sync its catalogue
	SourceDisabled   SourceState = "disabled"
)

// SourceStatus is a source's state, with when a failed stream retries and the
// last error.
type SourceStatus struct {
	State     SourceState
	RetryAt   time.Time
	LastError string
}

// Registry runs the enabled sources' connectors and streams, starting,
// stopping and replacing them as sources change while the server runs.
type Registry struct {
	// CatalogueSynced, if set before the first Apply, is told how long each
	// catalogue sync took.
	CatalogueSynced func(source string, took time.Duration)

	life     context.Context // the server's, which a catalogue sync ends with
	build    func(Source) (Connector, error)
	repo     InstrumentRepository
	sink     StreamSink
	statuses *bus.Hub[StreamState]
	clk      clock.Clock
	log      *slog.Logger

	mu      sync.Mutex
	ctx     context.Context // Run's, while it runs
	wg      sync.WaitGroup
	locks   map[string]*sync.Mutex    // by slug, held while a source changes
	applied map[string]Source         // by slug
	syncing map[string]bool           // by slug, while Apply syncs the catalogue
	running map[string]*runningSource // by slug
	failed  map[string]error          // enabled sources that could not start
	uses    map[*streamUse]struct{}
}

type runningSource struct {
	slug    string
	c       Connector
	streams *Streams
	cancel  context.CancelFunc
	done    chan struct{} // closed when its goroutines end, once started
	syncErr error         // the last catalogue sync's
	retryAt time.Time     // when a failed catalogue sync is tried again
}

// streamUse is one Acquire, which a source that starts later or again
// acquires from its new Streams.
type streamUse struct {
	in      Instrument
	tf      Timeframe
	release func() // from the running source's Streams, if any
}

// NewRegistry returns a Registry that builds a source's connector with build,
// syncs its catalogue into repo when it starts, and streams as Streams do.
// Catalogue syncs end when life does.
func NewRegistry(life context.Context, build func(Source) (Connector, error), repo InstrumentRepository, sink StreamSink, statuses *bus.Hub[StreamState], clk clock.Clock, log *slog.Logger) *Registry {
	return &Registry{
		life: life, build: build, repo: repo, sink: sink, statuses: statuses, clk: clk, log: log,
		locks: make(map[string]*sync.Mutex), applied: make(map[string]Source), syncing: make(map[string]bool), running: make(map[string]*runningSource), failed: make(map[string]error), uses: make(map[*streamUse]struct{}),
	}
}

// catalogueTimeout bounds a catalogue sync.
const catalogueTimeout = 30 * time.Second

// catalogueBackoff spaces the syncs of a catalogue whose last sync failed.
var catalogueBackoff = retry.Backoff{Base: 30 * time.Second, Max: 30 * time.Minute}

// Apply stops the source's running connector, if any, and starts it again if
// it is enabled. A source that cannot start is kept with its error. Apply
// ignores an older version than the one applied, and does not restart the
// source when only its name changed. It syncs the source's catalogue before
// the source runs, so its instruments can be subscribed to once it returns.
// Sources change independently.
func (r *Registry) Apply(s Source) {
	defer r.lock(s.Slug)()
	// Saving and applying a change are two steps, so an older version can
	// arrive after a newer one.
	r.mu.Lock()
	a, ok := r.applied[s.Slug]
	stale := ok && s.Version < a.Version
	if !stale {
		r.applied[s.Slug] = s
	}
	r.mu.Unlock()
	if stale || ok && a.Enabled == s.Enabled && bytes.Equal(a.Settings, s.Settings) && a.Credentials == s.Credentials {
		return
	}
	r.stop(s.Slug)
	if !s.Enabled {
		r.publish(s.Slug, StreamDisabled)
		return
	}
	c, err := r.build(s)
	if err != nil {
		r.log.Error("could not start a data source", "source", s.Slug, logx.KeyErr, err)
		r.mu.Lock()
		r.failed[s.Slug] = err
		r.mu.Unlock()
		r.publish(s.Slug, StreamDisconnected)
		return
	}
	c = Derive(c, r.clk)
	rs := &runningSource{slug: s.Slug, c: c, streams: NewStreams(c, r.sink, r.statuses, r.clk, r.log)}
	r.mu.Lock()
	r.syncing[s.Slug] = true
	r.mu.Unlock()
	// Not the caller's ctx: a change applies whether or not its request waits.
	rs.syncErr = r.syncCatalogue(r.life, rs)
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.syncing, s.Slug)
	r.running[s.Slug] = rs
	for u := range r.uses {
		if u.in.Source == s.Slug {
			u.release = rs.streams.Acquire(u.in, u.tf)
		}
	}
	if r.ctx != nil {
		r.start(r.ctx, rs) //nolint:contextcheck // a source runs as long as Run, not as long as its caller
	}
}

// Remove stops a deleted source.
func (r *Registry) Remove(slug string) {
	defer r.lock(slug)()
	r.mu.Lock()
	delete(r.applied, slug)
	r.mu.Unlock()
	r.stop(slug)
	r.publish(slug, StreamDisabled)
}

// lock locks changes to a source, returning the unlock.
func (r *Registry) lock(slug string) func() {
	r.mu.Lock()
	l := r.locks[slug]
	if l == nil {
		l = new(sync.Mutex)
		r.locks[slug] = l
	}
	r.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// stop stops a source's connector and waits for it, forgetting the source.
func (r *Registry) stop(slug string) {
	r.mu.Lock()
	rs := r.running[slug]
	delete(r.running, slug)
	delete(r.failed, slug)
	for u := range r.uses {
		if u.in.Source == slug {
			u.release = nil
		}
	}
	r.mu.Unlock()
	if rs != nil && rs.cancel != nil {
		rs.cancel()
		<-rs.done
	}
}

// start runs a source's streams under Run's ctx, and syncs its catalogue
// again until a sync succeeds if the last one failed.
// It is called with r.mu held.
func (r *Registry) start(runCtx context.Context, rs *runningSource) {
	ctx, cancel := context.WithCancel(runCtx)
	rs.cancel, rs.done = cancel, make(chan struct{})
	resync := rs.syncErr != nil
	r.wg.Go(func() {
		defer close(rs.done)
		var wg sync.WaitGroup
		if resync {
			wg.Go(func() { r.resync(ctx, rs) })
		}
		_ = rs.streams.Run(ctx)
		wg.Wait()
	})
}

// syncCatalogue syncs a source's catalogue and logs the outcome.
func (r *Registry) syncCatalogue(ctx context.Context, rs *runningSource) error {
	ctx, cancel := context.WithTimeout(ctx, catalogueTimeout)
	defer cancel()
	start := r.clk.Now()
	diff, err := SyncCatalogue(ctx, r.repo, rs.slug, rs.c)
	if r.CatalogueSynced != nil {
		r.CatalogueSynced(rs.slug, r.clk.Now().Sub(start))
	}
	if err != nil {
		r.log.Error("could not sync the instrument catalogue", "source", rs.slug, logx.KeyErr, err)
		return err
	}
	r.log.Info("synced the instrument catalogue", "source", rs.slug, "new", len(diff.New), "delisted", len(diff.Delisted), "changed", len(diff.Changed))
	return nil
}

// resync syncs a source's catalogue with backoff until a sync succeeds or ctx
// ends. As stop waits for it, a sync never outlives the source it was for.
func (r *Registry) resync(ctx context.Context, rs *runningSource) {
	for attempt := 0; ; attempt++ {
		delay := catalogueBackoff.Delay(attempt)
		r.mu.Lock()
		rs.retryAt = r.clk.Now().Add(delay)
		r.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		err := r.syncCatalogue(ctx, rs)
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		rs.syncErr = err
		if err == nil {
			rs.retryAt = time.Time{}
		}
		r.mu.Unlock()
		if err == nil {
			return
		}
	}
}

// publish sends state to every series of the source in use.
func (r *Registry) publish(slug string, state StreamState) {
	r.mu.Lock()
	var topics []string
	for u := range r.uses {
		if u.in.Source == slug {
			topics = append(topics, CandleTopic(u.in.ID, u.tf))
		}
	}
	r.mu.Unlock()
	for _, t := range topics {
		r.statuses.Publish(t, state)
	}
}

// Run runs the sources until ctx is done, then stops them.
func (r *Registry) Run(ctx context.Context) error {
	r.mu.Lock()
	r.ctx = ctx
	for _, rs := range r.running {
		r.start(ctx, rs)
	}
	r.mu.Unlock()
	<-ctx.Done()
	r.mu.Lock()
	r.ctx = nil
	r.mu.Unlock()
	r.wg.Wait()
	return nil
}

// Acquire adds a user of an instrument's series, as Streams.Acquire does,
// which lasts across its source stopping and starting again.
func (r *Registry) Acquire(in Instrument, tf Timeframe) (release func()) {
	u := &streamUse{in: in, tf: tf}
	r.mu.Lock()
	r.uses[u] = struct{}{}
	if rs := r.running[in.Source]; rs != nil {
		u.release = rs.streams.Acquire(in, tf)
	}
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.uses, u)
			release := u.release
			r.mu.Unlock()
			if release != nil {
				release()
			}
		})
	}
}

// Connector implements Connectors.
func (r *Registry) Connector(slug string) Connector {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rs := r.running[slug]; rs != nil {
		return rs.c
	}
	return nil
}

// Applied returns the slugs of the sources it was given, running or not.
func (r *Registry) Applied() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.applied))
}

// Slugs implements Connectors.
func (r *Registry) Slugs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.running))
}

// Status returns how a source is doing; a source it never applied is
// disabled.
func (r *Registry) Status(slug string) SourceStatus {
	r.mu.Lock()
	rs, failed, syncing := r.running[slug], r.failed[slug], r.syncing[slug]
	var syncErr error
	var syncAt time.Time
	if rs != nil {
		syncErr, syncAt = rs.syncErr, rs.retryAt
	}
	r.mu.Unlock()
	switch {
	case syncing:
		return SourceStatus{State: SourceConnecting}
	case failed != nil:
		return SourceStatus{State: SourceFailed, LastError: failed.Error()}
	case rs == nil:
		return SourceStatus{State: SourceDisabled}
	}
	if syncErr != nil {
		return SourceStatus{State: SourceFailed, RetryAt: syncAt, LastError: syncErr.Error()}
	}
	st := SourceStatus{State: SourceConnected}
	if retryAt, err := rs.streams.Failing(); !retryAt.IsZero() {
		st.State, st.RetryAt = SourceConnecting, retryAt
		if err != nil {
			st.LastError = err.Error()
		}
	}
	return st
}
