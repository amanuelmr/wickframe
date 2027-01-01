// SPDX-License-Identifier: AGPL-3.0-only

// Package cache keeps one live instance of each indicator series in use, fed
// by the series' candles and shared by its users, and computes older ranges
// by replay (06-indicators §4).
package cache

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

const (
	// RingSize is how many of a series' newest closed bars, with their
	// outputs, are kept in memory; up to SnapshotEvery more are kept until
	// the ring can start at a snapshot.
	RingSize = 5000
	// SnapshotEvery is how many closed bars apart the snapshots are.
	SnapshotEvery = 1000
	// IdleTimeout is how long a series is kept after its last user leaves.
	IdleTimeout = 10 * time.Minute
	// valueWait bounds how long Value waits for the series to process a bar.
	valueWait = 5 * time.Second
)

var initBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// Key identifies an indicator series.
type Key struct {
	InstrumentID int32
	TF           marketdata.Timeframe
	ID           string
	Version      int
	Params       string // the resolved params as a sorted query string
	// Adjust is how the series' bars are adjusted for corporate actions; a
	// series reads all its bars one way (04-market-data §9).
	Adjust marketdata.Adjustment
}

func (k Key) String() string {
	s := fmt.Sprintf("%d.%s.%s.v%d.%s", k.InstrumentID, k.TF, k.ID, k.Version, k.Params)
	if k.Adjust != marketdata.Raw {
		s += ".adjust=" + string(k.Adjust)
	}
	return s
}

// Topic is the bus topic of a series' events.
func Topic(k Key) string { return "indicator." + k.String() }

// Event is a series' outputs for one bar. Closed events are published with
// Publish, forming ones with PublishConflatable; a correction or a backfill
// publishes the closed bars it changed again.
type Event struct {
	Key     Key
	T       int64
	Outputs indicator.Output
	Closed  bool
}

// Catalog is the indicators a cache computes.
type Catalog interface {
	// Lookup returns the descriptor of indicator id, if the user of ctx, if
	// any, may use it.
	Lookup(ctx context.Context, id string) (indicator.Descriptor, bool)
	// New returns an instance of the indicator d describes, with params p.
	New(d indicator.Descriptor, p indicator.Params) (indicator.Indicator, error)
}

// Registry is the Catalog of a registry's indicators, which every user may
// use.
func Registry(reg *indicator.Registry) Catalog { return registry{reg} }

type registry struct{ reg *indicator.Registry }

func (r registry) Lookup(_ context.Context, id string) (indicator.Descriptor, bool) {
	return r.reg.Lookup(id)
}

func (r registry) New(d indicator.Descriptor, p indicator.Params) (indicator.Indicator, error) {
	return r.reg.New(d.ID, p) //nolint:wrapcheck // the cache names the series
}

// Cache holds the indicator series in use.
type Cache struct {
	catalog Catalog
	store   marketdata.CandleRepository
	history *marketdata.History
	candles *bus.Hub[marketdata.CandleUpdate]
	gaps    *bus.Hub[marketdata.Gap]
	events  *bus.Hub[Event]
	log     *slog.Logger

	mu     sync.Mutex
	ctx    context.Context // Run's, while it runs
	wg     sync.WaitGroup
	series map[Key]*series
}

// New returns a Cache that reads each series' candles from the candles hub
// under its CandleTopic, its recovered gaps from gaps, stored bars from store
// and missing ones through history, and publishes on events.
func New(catalog Catalog, store marketdata.CandleRepository, history *marketdata.History,
	candles *bus.Hub[marketdata.CandleUpdate], gaps *bus.Hub[marketdata.Gap], events *bus.Hub[Event], log *slog.Logger,
) *Cache {
	return &Cache{
		catalog: catalog, store: store, history: history, candles: candles, gaps: gaps, events: events, log: log,
		series: make(map[Key]*series),
	}
}

// Run computes the series in use until ctx is done.
func (c *Cache) Run(ctx context.Context) error {
	c.mu.Lock()
	c.ctx = ctx
	for _, s := range c.series {
		c.start(ctx, s)
	}
	c.mu.Unlock()
	<-ctx.Done()
	c.mu.Lock()
	c.ctx = nil
	c.mu.Unlock()
	c.wg.Wait()
	return nil
}

// start runs a series until it is evicted or runCtx ends. It is called with
// c.mu held.
func (c *Cache) start(runCtx context.Context, s *series) {
	ctx, cancel := context.WithCancel(runCtx)
	s.cancel = cancel
	c.wg.Go(func() { s.run(ctx) })
}

// Resolve returns the key of indicator id with params on an instrument's
// series, and its descriptor, if the user of ctx may use it.
func (c *Cache) Resolve(ctx context.Context, in marketdata.Instrument, tf marketdata.Timeframe, adj marketdata.Adjustment, id string, params map[string]any) (Key, indicator.Descriptor, indicator.Params, error) {
	d, ok := c.catalog.Lookup(ctx, id)
	if !ok {
		return Key{}, d, nil, fmt.Errorf("%w: %q", indicator.ErrUnknown, id)
	}
	p, err := d.Resolve(params)
	if err != nil {
		return Key{}, d, nil, err //nolint:wrapcheck // a *indicator.ParamError for the caller
	}
	q := make(url.Values, len(p))
	for k, v := range p {
		q.Set(k, fmt.Sprint(v))
	}
	return Key{InstrumentID: in.ID, TF: tf, ID: id, Version: d.Version, Params: q.Encode(), Adjust: adj}, d, p, nil
}

// Acquire adds a user of a series, starting it if it is not live, and returns
// the handle the user reads it through. IdleTimeout after its last user
// releases it, the series is evicted.
func (c *Cache) Acquire(ctx context.Context, in marketdata.Instrument, tf marketdata.Timeframe, adj marketdata.Adjustment, id string, params map[string]any) (*Handle, error) {
	key, d, p, err := c.Resolve(ctx, in, tf, adj, id, params)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.series[key]
	if s == nil {
		s = c.newSeries(ctx, key, in, d, p)
		c.series[key] = s
		if c.ctx != nil {
			c.start(c.ctx, s) //nolint:contextcheck // the series outlives its first user, so it runs under Run's context
		}
		c.log.Info("started an indicator series", "series", key.String())
	}
	s.users++
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	h := &Handle{s: s}
	h.release = sync.OnceFunc(func() { c.release(s) })
	return h, nil
}

func (c *Cache) release(s *series) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.users--; s.users > 0 {
		return
	}
	s.idle = time.AfterFunc(IdleTimeout, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		// A user may have returned while this waited for the lock.
		if s.users > 0 || c.series[s.key] != s {
			return
		}
		delete(c.series, s.key)
		if s.cancel != nil {
			s.cancel()
		} else {
			s.closeSubs()
		}
		c.log.Info("evicted an idle indicator series", "series", s.key.String())
	})
}

// Users returns how many users hold the series with key, and whether it is
// live, which it stays for IdleTimeout after its last user leaves.
func (c *Cache) Users(key Key) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.series[key]; s != nil {
		return s.users, true
	}
	return 0, false
}

// Series returns the outputs of an indicator for the newest limit closed bars
// with r.From <= T < r.To, with the page of bars. Bars a live series holds past their
// settle period come from it; the others are computed by replay from WarmUp
// plus Settle bars earlier, which are loaded cache-first.
func (c *Cache) Series(ctx context.Context, in marketdata.Instrument, tf marketdata.Timeframe, adj marketdata.Adjustment, id string, params map[string]any,
	r marketdata.Range, limit int,
) (marketdata.Page, []indicator.Output, indicator.Descriptor, error) {
	key, d, p, err := c.Resolve(ctx, in, tf, adj, id, params)
	if err != nil {
		return marketdata.Page{}, nil, d, err
	}
	page, err := c.history.Adjusted(ctx, in, tf, adj, r, limit)
	bars := page.Candles
	if err != nil || len(bars) == 0 {
		return page, nil, d, err //nolint:wrapcheck // History's own errors, such as a *marketdata.SourceError
	}
	c.mu.Lock()
	s := c.series[key]
	c.mu.Unlock()
	if s != nil {
		if outs, ok, err := s.outputs(ctx, bars); err != nil || ok {
			return page, outs, d, err
		}
	}
	var warm marketdata.Page
	if d.Anchor != nil {
		// Every bar since the period's start; daily and longer bars are at least a day long.
		from := d.Anchor(p)(bars[0].T)
		bar, ok := marketdata.BarLength(tf)
		if !ok {
			bar = 24 * time.Hour
		}
		if warm, err = c.history.Adjusted(ctx, in, tf, adj, marketdata.Range{From: from, To: bars[0].T}, int((bars[0].T-from)/bar.Milliseconds())+1); err != nil {
			return marketdata.Page{}, nil, d, err //nolint:wrapcheck // as above
		}
	} else if n := d.WarmUp(p) + d.Settle(p); n > 0 {
		if warm, err = c.history.Adjusted(ctx, in, tf, adj, marketdata.Range{From: 0, To: bars[0].T}, n); err != nil {
			return marketdata.Page{}, nil, d, err //nolint:wrapcheck // as above
		}
	}
	ind, err := c.catalog.New(d, p)
	if err != nil {
		return marketdata.Page{}, nil, d, fmt.Errorf("indicator series: %w", err)
	}
	fresh := ind.Snapshot()
	gaps := slices.Concat(warm.Gaps, page.Gaps)
	all := slices.Concat(warm.Candles, bars)
	outs := make([]indicator.Output, 0, len(all))
	for i := 0; i < len(all); {
		j := i + 1
		for j < len(all) && !marketdata.GapBetween(gaps, all[j-1].T, all[j].T) {
			j++
		}
		restore(ind, fresh)
		outs = append(outs, closeAll(ind, all[i:j])...)
		i = j
	}
	if err := failed(ind); err != nil {
		return marketdata.Page{}, nil, d, fmt.Errorf("indicator series: %w", err)
	}
	return page, outs[len(warm.Candles):], d, nil
}

// Handle is one user's hold on a live series.
type Handle struct {
	s       *series
	release func()
}

// Key returns the series' key.
func (h *Handle) Key() Key { return h.s.key }

// Descriptor returns the series' indicator descriptor.
func (h *Handle) Descriptor() indicator.Descriptor { return h.s.d }

// Release ends the hold; later calls do nothing.
func (h *Handle) Release() { h.release() }

// Value returns the outputs for a candle update of the series once the
// series has processed it, so they include every closed bar before it. It
// reports false for a bar older than the series holds, a forming bar that has
// since closed, and a bar the series has not processed within a few seconds.
func (h *Handle) Value(ctx context.Context, u marketdata.CandleUpdate) (indicator.Output, bool) {
	s := h.s
	timer := time.NewTimer(valueWait)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.ready {
			if out, ok, done := s.value(u); done {
				s.mu.Unlock()
				return out, ok
			}
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return indicator.Output{}, false
		case <-timer.C:
			s.c.log.Warn("an indicator series did not process a bar in time", "series", s.key.String(), "t", u.T)
			return indicator.Output{}, false
		}
	}
}

// Backfilled applies a recovered gap of the series' candles, which the store
// holds, and returns when the series' outputs include them. Applying a gap
// again changes nothing.
func (h *Handle) Backfilled(ctx context.Context, g marketdata.Gap) error {
	s := h.s
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	return s.backfill(ctx, g)
}

// series is one live indicator series.
type series struct {
	c   *Cache
	key Key
	in  marketdata.Instrument
	d   indicator.Descriptor
	p   indicator.Params

	sub    *bus.Sub[marketdata.CandleUpdate]
	gapSub *bus.Sub[marketdata.Gap]
	seed   []marketdata.CandleUpdate // published before sub started

	// Guarded by Cache.mu.
	users  int
	idle   *time.Timer
	cancel context.CancelFunc

	mu      sync.Mutex
	changed chan struct{} // closed and replaced after each change
	ready   bool
	ind     indicator.Indicator
	fresh   indicator.State // ind's state before any bar
	ring    []entry
	base    int   // closed bars before ring[0], counted from the first loaded
	first   int64 // the open time of the first loaded bar, or MinInt64 if the source keeps none older
	snaps   []snapshot
	pos     int64 // open time of the newest bar processed, closed or forming
	// An adjusted series loads again once an update reaches until, the next
	// ex-date, or the corporate actions change from version.
	until   int64
	version int64
	stale   bool
}

type entry struct {
	bar marketdata.Candle
	out indicator.Output
	// restart is set on the first bar after an unrecoverable gap, where the
	// indicator starts over.
	restart bool
}

// snapshot is the indicator's state after the series' first n closed bars.
type snapshot struct {
	n     int
	state indicator.State
}

// newSeries subscribes before the series loads its history, so no closed bar
// is missed in between. The newest closed bar published before that may not
// be stored yet, so it is taken from a seeded subscription.
func (c *Cache) newSeries(ctx context.Context, key Key, in marketdata.Instrument, d indicator.Descriptor, p indicator.Params) *series {
	s := &series{c: c, key: key, in: in, d: d, p: p, changed: make(chan struct{})}
	s.subscribe(ctx)
	return s
}

// subscribe subscribes to the series' candles and gaps, and takes the newest
// updates published before; it reads only updates already queued.
func (s *series) subscribe(ctx context.Context) {
	topic := marketdata.CandleTopic(s.in.ID, s.key.TF)
	s.sub = s.c.candles.SubscribeLossless(topic)
	s.gapSub = s.c.gaps.SubscribeLossless(topic)
	seeded := s.c.candles.Subscribe(topic)
	done, cancel := context.WithCancel(ctx)
	cancel()
	s.seed = nil
	for {
		u, err := seeded.Next(done)
		if err != nil {
			break
		}
		s.seed = append(s.seed, u)
	}
	seeded.Close()
}

func (s *series) closeSubs() {
	s.sub.Close()
	s.gapSub.Close()
}

// run keeps the series loaded and following its candles. If its candle
// subscription falls behind, it subscribes and loads again.
func (s *series) run(ctx context.Context) {
	defer func() { s.closeSubs() }()
	for {
		for failures := 0; ; failures++ {
			err := s.load(ctx)
			if err == nil {
				break
			}
			delay := initBackoff.Delay(failures)
			s.c.log.Warn("load an indicator series", "series", s.key.String(), logx.KeyErr, err, "retry_in", delay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		err := s.follow(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errAdjustedAgain) {
			s.c.log.Info("loading an indicator series again, as the corporate actions its bars are adjusted for changed", "series", s.key.String())
		} else {
			s.c.log.Error("an indicator series lost its candles; loading it again", "series", s.key.String(), logx.KeyErr, err)
		}
		s.mu.Lock()
		s.ready = false
		s.notify()
		s.mu.Unlock()
		s.closeSubs()
		s.subscribe(ctx)
	}
}

// follow applies the series' candle updates and recovered gaps until ctx is
// done or the candle subscription ends.
func (s *series) follow(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var readers sync.WaitGroup
	defer readers.Wait()
	defer cancel()
	candles, gaps := make(chan marketdata.CandleUpdate), make(chan marketdata.Gap)
	errc := make(chan error, 1)
	readers.Go(func() { errc <- forward(ctx, s.sub, candles) })
	readers.Go(func() { _ = forward(ctx, s.gapSub, gaps) })
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errc:
			return err
		case u := <-candles:
			s.apply(u)
			s.mu.Lock()
			stale, err := s.stale, failed(s.ind)
			s.mu.Unlock()
			if stale {
				return errAdjustedAgain
			}
			if err != nil {
				return err
			}
		case g := <-gaps:
			if err := s.backfill(ctx, g); err != nil && ctx.Err() == nil {
				s.c.log.Warn("apply a backfill to an indicator series", "series", s.key.String(), logx.KeyErr, err)
			}
		}
	}
}

// errAdjustedAgain ends following an adjusted series whose bars now read
// adjusted for other corporate actions.
var errAdjustedAgain = errors.New("the corporate actions changed")

func forward[T any](ctx context.Context, sub *bus.Sub[T], to chan<- T) error {
	for {
		v, err := sub.Next(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the caller logs it
		}
		select {
		case to <- v:
		case <-ctx.Done():
			return nil
		}
	}
}

// load computes the series over its newest RingSize bars, with WarmUp plus
// Settle bars before them, loaded cache-first, then applies the seed.
func (s *series) load(ctx context.Context) error {
	ind, err := s.c.catalog.New(s.d, s.p)
	if err != nil {
		return fmt.Errorf("indicator series %s: %w", s.key, err)
	}
	limit := RingSize + s.d.WarmUp(s.p) + s.d.Settle(s.p)
	version := s.c.history.ActionsVersion()
	page, err := s.c.history.Adjusted(ctx, s.in, s.key.TF, s.key.Adjust, marketdata.Range{From: 0, To: math.MaxInt64}, limit)
	if err != nil {
		return fmt.Errorf("indicator series %s: %w", s.key, err)
	}
	bars := page.Candles
	s.mu.Lock()
	s.until, s.version, s.stale = page.Until, version, false
	s.ind, s.fresh = ind, ind.Snapshot()
	s.ring, s.base = nil, 0
	s.snaps = []snapshot{{0, s.fresh}}
	gap := func(i int) bool { return i > 0 && marketdata.GapBetween(page.Gaps, bars[i-1].T, bars[i].T) }
	// Close the bars in runs that end before a gap or at a snapshot.
	for i := 0; i < len(bars); {
		n, j := s.base+len(s.ring), i+1
		for j < len(bars) && (n+j-i)%SnapshotEvery != 0 && !gap(j) {
			j++
		}
		if gap(i) {
			restore(s.ind, s.fresh)
		}
		for k, out := range closeAll(s.ind, bars[i:j]) {
			s.record(bars[i+k], out, k == 0 && gap(i))
		}
		i = j
	}
	if err := failed(ind); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("indicator series %s: %w", s.key, err)
	}
	if len(bars) > 0 {
		s.first, s.pos = bars[0].T, bars[len(bars)-1].T
		// The source keeps no older bar, so every computation starts here.
		if page.Complete && len(bars) < limit {
			s.first = math.MinInt64
		}
	}
	s.ready = true
	s.notify()
	s.mu.Unlock()
	for _, u := range s.seed {
		s.apply(u)
	}
	s.seed = nil
	return nil
}

func (s *series) waitReady(ctx context.Context) error {
	for {
		s.mu.Lock()
		ready, changed := s.ready, s.changed
		s.mu.Unlock()
		if ready {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return fmt.Errorf("indicator series %s: %w", s.key, ctx.Err())
		}
	}
}

// apply processes a candle update of the series.
func (s *series) apply(u marketdata.CandleUpdate) {
	s.mu.Lock()
	if s.key.Adjust != marketdata.Raw && (u.T >= s.until || s.c.history.ActionsVersion() != s.version) {
		s.stale = true
		s.mu.Unlock()
		return
	}
	var events []Event
	if u.Closed {
		events = s.merge([]marketdata.Candle{candle(u)})
	} else if u.T > s.lastT() {
		events = []Event{{Key: s.key, T: u.T, Outputs: s.ind.Update(candle(u))}}
	}
	s.pos = max(s.pos, u.T)
	s.notify()
	s.mu.Unlock()
	s.publish(events)
}

// backfill merges the stored bars of a recovered gap.
func (s *series) backfill(ctx context.Context, g marketdata.Gap) error {
	bars, err := s.c.store.Candles(ctx, marketdata.CandleRange{
		InstrumentID: s.key.InstrumentID, TF: s.key.TF, From: g.From, To: g.To, Limit: math.MaxInt32,
	})
	if err != nil {
		return fmt.Errorf("indicator series %s: %w", s.key, err)
	}
	adjusted, err := s.c.history.Adjust(ctx, s.in, s.key.TF, s.key.Adjust, bars)
	if err != nil {
		return fmt.Errorf("indicator series %s: %w", s.key, err)
	}
	bars = adjusted.Candles
	s.mu.Lock()
	events := s.merge(bars)
	if g.Status == marketdata.GapUnrecoverable {
		events = append(events, s.restartAfter(g)...)
	}
	s.notify()
	s.mu.Unlock()
	s.publish(events)
	return nil
}

// restartAfter marks the first bar after an unrecoverable gap in the ring and
// replays the series from it. It is called with s.mu held.
func (s *series) restartAfter(g marketdata.Gap) []Event {
	for i := 1; i < len(s.ring); i++ {
		if !s.ring[i].restart && marketdata.GapBetween([]marketdata.Range{g.Range}, s.ring[i-1].bar.T, s.ring[i].bar.T) {
			s.ring[i].restart = true
			return s.replay(i)
		}
	}
	return nil
}

// merge adds closed bars, oldest first: a newer bar is committed, and a bar
// that is missing or has a lower Rev in the ring replaces it there and the
// series is replayed from the nearest snapshot at or before it. Bars older
// than the ring are ignored. It is called with s.mu held and returns the
// events to publish.
func (s *series) merge(bars []marketdata.Candle) []Event {
	var events []Event
	first := -1
	for _, b := range bars {
		if len(s.ring) > 0 && b.T < s.ring[0].bar.T {
			continue
		}
		i, found := slices.BinarySearchFunc(s.ring, b.T, func(e entry, t int64) int { return cmp.Compare(e.bar.T, t) })
		switch {
		case found && s.ring[i].bar.Rev >= b.Rev:
			continue
		case found:
			s.ring[i].bar = b
		case i == len(s.ring) && first < 0:
			events = append(events, s.commit(b, false))
			continue
		default:
			s.ring = slices.Insert(s.ring, i, entry{bar: b})
		}
		if first < 0 || i < first {
			first = i
		}
	}
	if first >= 0 {
		events = append(events, s.replay(first)...)
	}
	return events
}

// commit closes a bar newer than the ring's, starting over first if it is
// the first after an unrecoverable gap, keeping a snapshot every
// SnapshotEvery bars, and trims the ring to start at a snapshot.
func (s *series) commit(b marketdata.Candle, restart bool) Event {
	if restart {
		restore(s.ind, s.fresh)
	}
	return s.record(b, s.ind.Close(b), restart)
}

// record adds a closed bar with its outputs to the ring, as commit does.
func (s *series) record(b marketdata.Candle, out indicator.Output, restart bool) Event {
	s.ring = append(s.ring, entry{b, out, restart})
	if n := s.base + len(s.ring); n%SnapshotEvery == 0 {
		s.snaps = append(s.snaps, snapshot{n, s.ind.Snapshot()})
	}
	if len(s.ring) > RingSize+SnapshotEvery {
		keep := s.base + len(s.ring) - RingSize
		i, _ := slices.BinarySearchFunc(s.snaps, keep+1, func(sn snapshot, n int) int { return cmp.Compare(sn.n, n) })
		cut := s.snaps[i-1].n
		s.ring = slices.Delete(s.ring, 0, cut-s.base)
		s.base = cut
		s.snaps = slices.Delete(s.snaps, 0, i-1)
	}
	return Event{Key: s.key, T: b.T, Outputs: out, Closed: true}
}

// replay restores the snapshot at or before ring[i] and closes the ring's
// bars from there, returning the events of the bars from ring[i] on. It is
// called with s.mu held.
func (s *series) replay(i int) []Event {
	n := s.base + i
	k, _ := slices.BinarySearchFunc(s.snaps, n+1, func(sn snapshot, n int) int { return cmp.Compare(sn.n, n) })
	snap := s.snaps[k-1]
	restore(s.ind, snap.state)
	s.snaps = s.snaps[:k]
	events := make([]Event, 0, len(s.ring)-i)
	for j := snap.n - s.base; j < len(s.ring); j++ {
		if s.ring[j].restart {
			restore(s.ind, s.fresh)
		}
		s.ring[j].out = s.ind.Close(s.ring[j].bar)
		if m := s.base + j + 1; m%SnapshotEvery == 0 {
			s.snaps = append(s.snaps, snapshot{m, s.ind.Snapshot()})
		}
		if j >= i {
			events = append(events, Event{Key: s.key, T: s.ring[j].bar.T, Outputs: s.ring[j].out, Closed: true})
		}
	}
	return events
}

// value returns the outputs for u if the series has processed it, with done
// false if it has not yet. It is called with s.mu held.
func (s *series) value(u marketdata.CandleUpdate) (out indicator.Output, ok, done bool) {
	if !u.Closed {
		if s.pos < u.T {
			return out, false, false
		}
		if u.T <= s.lastT() {
			return out, false, true
		}
		return s.ind.Update(candle(u)), true, true
	}
	if len(s.ring) == 0 || u.T < s.ring[0].bar.T {
		return out, false, true
	}
	i, found := slices.BinarySearchFunc(s.ring, u.T, func(e entry, t int64) int { return cmp.Compare(e.bar.T, t) })
	if found && s.ring[i].bar.Rev >= u.Rev {
		return s.ring[i].out, true, true
	}
	return out, false, false
}

// outputs returns the ring's outputs for bars, once the series is ready, or
// false if the ring lacks one of them or holds it within WarmUp plus Settle
// bars of the first one loaded, or for an anchored indicator in the period
// the first one loaded is in, unless the source keeps no older bar, where its
// output still depends on that start.
func (s *series) outputs(ctx context.Context, bars []marketdata.Candle) ([]indicator.Output, bool, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	outs := make([]indicator.Output, len(bars))
	for k, b := range bars {
		i, found := slices.BinarySearchFunc(s.ring, b.T, func(e entry, t int64) int { return cmp.Compare(e.bar.T, t) })
		if !found || s.base+i < s.d.WarmUp(s.p)+s.d.Settle(s.p) || s.d.Anchor != nil && s.d.Anchor(s.p)(b.T) < s.first {
			return nil, false, nil
		}
		outs[k] = s.ring[i].out
	}
	return outs, true, nil
}

func (s *series) lastT() int64 {
	if len(s.ring) == 0 {
		return math.MinInt64
	}
	return s.ring[len(s.ring)-1].bar.T
}

// notify wakes the waiters in Value; it is called with s.mu held.
func (s *series) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *series) publish(events []Event) {
	topic := Topic(s.key)
	for _, e := range events {
		if e.Closed {
			s.c.events.Publish(topic, e)
		} else {
			s.c.events.PublishConflatable(topic, e)
		}
	}
}

// closeAll closes bars in order, in one call for an indicator that computes
// elsewhere.
func closeAll(ind indicator.Indicator, bars []marketdata.Candle) []indicator.Output {
	if b, ok := ind.(interface {
		CloseAll([]marketdata.Candle) []indicator.Output
	}); ok {
		return b.CloseAll(bars)
	}
	outs := make([]indicator.Output, len(bars))
	for i, b := range bars {
		outs[i] = ind.Close(b)
	}
	return outs
}

// failed returns why an indicator that computes elsewhere lost its state,
// after which its series must be computed again by a new instance.
func failed(ind indicator.Indicator) error {
	if f, ok := ind.(interface{ Failed() error }); ok {
		return f.Failed() //nolint:wrapcheck // the callers name the series
	}
	return nil
}

// restore sets an indicator to a state it took itself.
func restore(ind indicator.Indicator, state indicator.State) {
	if err := ind.Restore(state); err != nil {
		panic("indicator: an indicator's own snapshot was refused: " + err.Error())
	}
}

func candle(u marketdata.CandleUpdate) marketdata.Candle {
	return marketdata.Candle{InstrumentID: u.InstrumentID, TF: u.Sub.TF, T: u.T, O: u.O, H: u.H, L: u.L, C: u.C, V: u.V, Rev: u.Rev}
}
