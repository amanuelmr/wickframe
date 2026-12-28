// SPDX-License-Identifier: AGPL-3.0-only

package alert

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// Market is the market data the engine reads besides the live updates.
type Market interface {
	// Instrument returns the instrument with a key, such as binance:BTCUSDT.
	Instrument(ctx context.Context, key string) (marketdata.Instrument, error)
	// Closed returns the newest stored closed bars of a range, oldest first.
	Closed(ctx context.Context, r marketdata.CandleRange) ([]marketdata.Candle, error)
	// Acquire keeps a series streaming until release is called: streams run
	// only while something uses them (04-market-data §1.1).
	Acquire(in marketdata.Instrument, tf marketdata.Timeframe) (release func())
}

// Indicators gives indicator outputs as charts show them (ADR-0010).
type Indicators interface {
	Acquire(ctx context.Context, in marketdata.Instrument, tf marketdata.Timeframe, id string, params map[string]any) (IndicatorHandle, error)
}

// IndicatorHandle is one indicator series held for the engine.
type IndicatorHandle interface {
	// Value returns the outputs at an update's bar, once the series has it.
	Value(ctx context.Context, u marketdata.CandleUpdate) (indicator.Output, bool)
	// Backfilled waits for the series to take in a backfilled gap.
	Backfilled(ctx context.Context, g marketdata.Gap) error
	Release()
}

// Metrics records what the engine does (07-alerts §8).
type Metrics interface {
	Active(n int)
	Evaluated(took, lag time.Duration)
	Fired(p Policy, late bool)
}

// Engine tuning.
const (
	// queue is how many updates a series worker holds. A worker that falls
	// this far behind stalls its lossless subscription, which the bus then
	// ends, and the worker restarts from storage; market data is never held up
	// for longer than the bus's stall timeout.
	queue = 256
	// checkpointEvery is how often a forming bar's evaluation state is stored
	// without a firing (07-alerts §2.2).
	checkpointEvery = 5 * time.Second
	// backfillWait is how long a worker holds live updates after a resumed
	// stream for the gap before them to be backfilled.
	backfillWait = 2 * time.Minute
	// page is how many stored bars a worker reads at a time.
	page = 1000
	// maxRestart caps the delay before a failed worker starts again.
	maxRestart = time.Minute
	// stableRun is how long a worker runs before its next failure starts
	// the backoff over.
	stableRun = time.Minute
)

// EngineConfig is what the engine runs on.
type EngineConfig struct {
	Repo       Repository
	Market     Market
	Indicators Indicators
	Candles    *bus.Hub[marketdata.CandleUpdate]
	Gaps       *bus.Hub[marketdata.Gap]
	Metrics    Metrics
	Clock      clock.Clock
	Log        *slog.Logger
	// Drawings, if set, is checked before an alert on a drawing fires, and
	// Stale told of an alert that has drifted from its drawing.
	Drawings Drawings
	Stale    func(owner id.ID)
}

// Engine evaluates every enabled alert on every update of its series, in
// the server, whether or not a browser is open (FR-ALERT-09). Each series
// with alerts has one worker, which evaluates its updates in order (§2).
type Engine struct {
	cfg EngineConfig

	mu      sync.Mutex
	changed []id.ID
	wake    chan struct{}
}

// NewEngine returns an Engine.
func NewEngine(cfg EngineConfig) *Engine {
	return &Engine{cfg: cfg, wake: make(chan struct{}, 1)}
}

// Changed tells the engine an alert was created, changed or deleted.
func (e *Engine) Changed(a id.ID) {
	e.mu.Lock()
	e.changed = append(e.changed, a)
	e.mu.Unlock()
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

type seriesKey struct {
	instrument string
	tf         marketdata.Timeframe
}

func keyOf(a Alert) seriesKey { return seriesKey{a.Instrument, a.TF} }

type exit struct {
	key seriesKey
	w   *worker
	err error
}

// Run evaluates alerts until ctx is done.
func (e *Engine) Run(ctx context.Context) error {
	all, err := e.cfg.Repo.Enabled(ctx)
	if err != nil {
		return fmt.Errorf("load alerts: %w", err)
	}
	groups := map[seriesKey][]Owned{}
	for _, o := range all {
		groups[keyOf(o.Alert)] = append(groups[keyOf(o.Alert)], o)
	}
	workers := map[seriesKey]*worker{}
	stopping := map[seriesKey]*worker{} // stopped, perhaps still committing
	where := map[id.ID]seriesKey{}
	failures := map[seriesKey]int{}
	exits := make(chan exit)
	restart := make(chan seriesKey)
	var wg sync.WaitGroup
	start := func(k seriesKey, alerts []Owned) {
		w := newWorker(e, k, alerts, stopping[k])
		delete(stopping, k)
		workers[k] = w
		for _, o := range alerts {
			where[o.ID] = k
		}
		wg.Go(func() {
			err := w.run(ctx)
			close(w.done)
			select {
			case exits <- exit{k, w, err}:
			case <-ctx.Done():
			}
		})
	}
	for k, as := range groups {
		start(k, as)
	}
	active := func() { e.cfg.Metrics.Active(len(where)) }
	active()
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			for _, w := range workers {
				w.stop()
			}
			return nil
		case <-e.wake:
			e.mu.Lock()
			changed := e.changed
			e.changed = nil
			e.mu.Unlock()
			for _, a := range changed {
				o, err := e.cfg.Repo.OwnedAlert(ctx, a)
				if err != nil && !errors.Is(err, ErrNotFound) {
					e.cfg.Log.ErrorContext(ctx, "load an alert", "alert", a, logx.KeyErr, err)
					continue
				}
				live := err == nil && o.Enabled && !o.Expired(e.cfg.Clock.Now())
				k, had := where[a]
				if had && (!live || keyOf(o.Alert) != k) {
					delete(where, a)
					if w := workers[k]; w != nil && w.remove(a) == 0 {
						w.stop()
						stopping[k] = w
						delete(workers, k)
					}
					had = false
				}
				if !live {
					continue
				}
				k = keyOf(o.Alert)
				where[a] = k
				if w := workers[k]; w != nil {
					w.add(o, !had)
				} else {
					start(k, []Owned{o})
				}
			}
			active()
		case x := <-exits:
			if workers[x.key] != x.w || x.err == nil {
				continue
			}
			delete(workers, x.key)
			if e.cfg.Clock.Now().Sub(x.w.started) >= stableRun {
				failures[x.key] = 0
			}
			failures[x.key]++
			delay := min(time.Second<<min(failures[x.key]-1, 6), maxRestart)
			e.cfg.Log.ErrorContext(ctx, "alert worker failed; restarting it from the stored state", "instrument", x.key.instrument, "tf", x.key.tf.String(), "in", delay.String(), logx.KeyErr, x.err)
			time.AfterFunc(delay, func() {
				select {
				case restart <- x.key:
				case <-ctx.Done():
				}
			})
		case k := <-restart:
			if workers[k] != nil {
				continue
			}
			all, err := e.cfg.Repo.Enabled(ctx)
			if err != nil {
				e.cfg.Log.ErrorContext(ctx, "load alerts", logx.KeyErr, err)
				continue
			}
			var alerts []Owned
			for _, o := range all {
				if keyOf(o.Alert) == k {
					alerts = append(alerts, o)
				}
			}
			if len(alerts) > 0 {
				start(k, alerts)
			}
		}
	}
}

// entry is an alert as its worker evaluates it.
type entry struct {
	Owned
	dirty bool // its state changed since the last commit
}

// worker evaluates the alerts of one series in order.
type worker struct {
	e       *Engine
	key     seriesKey
	in      marketdata.Instrument
	quit    chan struct{}
	once    sync.Once
	done    chan struct{} // closed once run returns
	prev    *worker       // the series' worker before it, which run waits for
	started time.Time

	mu      sync.Mutex
	adds    []Owned
	removes []id.ID
	count   int
	wake    chan struct{}

	alerts     map[id.ID]*entry
	handles    map[string]*held
	closes     []float64 // closes of the newest closed bars, for moves
	last       int64     // newest closed bar evaluated
	checkpoint time.Time
	owed       []owed
}

// owed is a gap a hold ended without, as its backfill had not come: the
// alerts' states and the closes before it, to evaluate its bars from when
// they come, late (A5).
type owed struct {
	from, to int64
	states   map[id.ID]State
	gens     map[id.ID]int32
	closes   []float64
	done     map[int64]bool // bars stored when the hold ended, evaluated then
}

type held struct {
	h     IndicatorHandle
	users int
}

func newWorker(e *Engine, k seriesKey, alerts []Owned, prev *worker) *worker {
	return &worker{
		e: e, key: k, quit: make(chan struct{}), done: make(chan struct{}), prev: prev, started: e.cfg.Clock.Now(),
		wake: make(chan struct{}, 1), adds: alerts, count: len(alerts), alerts: map[id.ID]*entry{}, handles: map[string]*held{},
	}
}

func (w *worker) stop() { w.once.Do(func() { close(w.quit) }) }

// add puts an alert on the worker, or changes one it has.
func (w *worker) add(o Owned, isNew bool) {
	w.mu.Lock()
	w.adds = append(w.adds, o)
	if isNew {
		w.count++
	}
	w.mu.Unlock()
	w.signal()
}

// remove takes an alert off the worker and returns how many it has left.
func (w *worker) remove(a id.ID) int {
	w.mu.Lock()
	w.removes = append(w.removes, a)
	w.count--
	n := w.count
	w.mu.Unlock()
	w.signal()
	return n
}

func (w *worker) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// item is one input of a worker, from its candle or gap subscription.
type item struct {
	u   *marketdata.CandleUpdate
	gap *marketdata.Gap
	at  time.Time // when it was received
	err error
}

func (w *worker) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-w.quit:
			cancel()
		case <-ctx.Done():
		}
	}()
	defer func() {
		for _, h := range w.handles {
			h.h.Release()
		}
	}()
	if w.prev != nil {
		select {
		case <-w.prev.done:
		case <-ctx.Done():
			return nil
		}
		// Its last commits may be newer than the states this worker was given.
		if err := w.refresh(ctx); err != nil {
			return err
		}
	}
	in, err := w.e.cfg.Market.Instrument(ctx, w.key.instrument)
	if err != nil {
		return fmt.Errorf("instrument %s: %w", w.key.instrument, err)
	}
	w.in = in
	defer w.e.cfg.Market.Acquire(in, w.key.tf)()
	topic := marketdata.CandleTopic(in.ID, w.key.tf)
	candles, gaps := w.e.cfg.Candles.SubscribeLossless(topic), w.e.cfg.Gaps.SubscribeLossless(topic)
	defer candles.Close()
	defer gaps.Close()
	items := make(chan item, queue)
	var readers sync.WaitGroup
	defer readers.Wait()
	defer cancel()
	now := w.e.cfg.Clock.Now
	readers.Go(func() { read(ctx, candles, items, now, func(u marketdata.CandleUpdate) item { return item{u: &u} }) })
	readers.Go(func() { read(ctx, gaps, items, now, func(g marketdata.Gap) item { return item{gap: &g} }) })

	// The moves window ends at the last bar evaluated, which catching up
	// goes on from.
	w.mu.Lock()
	for _, o := range w.adds {
		w.last = max(w.last, o.State.LastClosedT)
	}
	w.mu.Unlock()
	if err := w.apply(ctx); err != nil {
		return err
	}
	if err := w.catchUp(ctx); err != nil {
		return err
	}
	var hold []marketdata.CandleUpdate
	var deadline <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.wake:
			if err := w.apply(ctx); err != nil {
				return err
			}
		case <-deadline:
			w.e.cfg.Log.WarnContext(ctx, "no backfill came for the gap before a resumed stream; evaluating what is stored, and the rest when it comes", "instrument", w.key.instrument, "tf", w.key.tf.String())
			o := owed{
				from: marketdata.NextBarT(w.last, w.key.tf, w.in.Session), to: hold[0].T,
				states: map[id.ID]State{}, gens: map[id.ID]int32{}, closes: slices.Clone(w.closes), done: map[int64]bool{},
			}
			for a, en := range w.alerts {
				o.states[a], o.gens[a] = en.State, en.Generation
			}
			w.owed = append(w.owed, o)
			if err := w.release(ctx, hold, nil); err != nil {
				return err
			}
			hold, deadline = nil, nil
		case it := <-items:
			switch {
			case it.err != nil:
				if ctx.Err() != nil {
					return nil
				}
				return it.err
			case it.gap != nil:
				if hold != nil && it.gap.To == hold[0].T {
					if err := w.release(ctx, hold, it.gap); err != nil {
						return err
					}
					hold, deadline = nil, nil
				} else if err := w.backfilled(ctx, *it.gap); err != nil {
					return err
				}
			case hold != nil:
				hold = append(hold, *it.u)
			case it.u.Closed && it.u.Resumed && w.last != 0 && marketdata.NextBarT(w.last, w.key.tf, w.in.Session) < it.u.T:
				// Bars are missing before a resumed stream's first bar: hold the
				// live updates until they are backfilled, so they are evaluated
				// first, in order (A5).
				hold, deadline = []marketdata.CandleUpdate{*it.u}, time.After(backfillWait)
			default:
				if err := w.evaluate(ctx, *it.u, false, it.at, nil); err != nil {
					return err
				}
			}
		}
	}
}

// refresh reads again the stored states of the alerts to add.
func (w *worker) refresh(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, o := range w.adds {
		fresh, err := w.e.cfg.Repo.OwnedAlert(ctx, o.ID)
		if errors.Is(err, ErrNotFound) {
			continue // the engine is told of the delete
		}
		if err != nil {
			return fmt.Errorf("alert %s: %w", o.ID, err)
		}
		if fresh.Generation == o.Generation {
			w.adds[i].State = fresh.State
		}
	}
	return nil
}

// read passes a subscription's events to items until it ends.
func read[T any](ctx context.Context, s *bus.Sub[T], items chan<- item, now func() time.Time, wrap func(T) item) {
	for {
		v, err := s.Next(ctx)
		it := item{err: err}
		if err == nil {
			it = wrap(v)
		}
		it.at = now()
		select {
		case items <- it:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

// apply takes in the alerts added and removed.
func (w *worker) apply(ctx context.Context) error {
	w.mu.Lock()
	adds, removes := w.adds, w.removes
	w.adds, w.removes = nil, nil
	w.mu.Unlock()
	for _, a := range removes {
		if en, ok := w.alerts[a]; ok {
			w.drop(en)
		}
	}
	reload := false
	for _, o := range adds {
		for _, op := range operands(o.Condition) {
			if op.Kind != Indicator {
				continue
			}
			k := handleKey(op)
			if h := w.handles[k]; h != nil {
				h.users++
				continue
			}
			h, err := w.e.cfg.Indicators.Acquire(ctx, w.in, w.key.tf, op.Indicator, op.Params)
			if err != nil {
				return fmt.Errorf("indicator %s of alert %s: %w", op.Indicator, o.ID, err)
			}
			w.handles[k] = &held{h: h, users: 1}
		}
		// A change that does not start the evaluation over keeps the state
		// this worker has, which may be newer than the stored one.
		en := &entry{Owned: o}
		if old, ok := w.alerts[o.ID]; ok {
			if old.Generation == o.Generation {
				en.State, en.dirty = old.State, old.dirty
			}
			w.drop(old)
		}
		w.alerts[o.ID] = en
		reload = reload || o.Condition.Bars >= len(w.closes)
	}
	if !reload {
		return nil
	}
	bars := 0
	for _, en := range w.alerts {
		bars = max(bars, en.Condition.Bars)
	}
	if bars == 0 {
		return nil
	}
	to := int64(math.MaxInt64)
	if w.last != 0 {
		to = marketdata.NextBarT(w.last, w.key.tf, w.in.Session)
	}
	cs, err := w.e.cfg.Market.Closed(ctx, marketdata.CandleRange{InstrumentID: w.in.ID, TF: w.key.tf, To: to, Limit: bars})
	if err != nil {
		return fmt.Errorf("closes for moves: %w", err)
	}
	w.closes = w.closes[:0]
	for _, c := range cs {
		w.closes = append(w.closes, c.C)
	}
	return nil
}

func (w *worker) drop(en *entry) {
	for _, op := range operands(en.Condition) {
		if op.Kind != Indicator {
			continue
		}
		k := handleKey(op)
		if h := w.handles[k]; h != nil {
			if h.users--; h.users == 0 {
				h.h.Release()
				delete(w.handles, k)
			}
		}
	}
	delete(w.alerts, en.ID)
}

// catchUp evaluates the bars stored since the alerts were last evaluated,
// such as while the server was stopped, as late (A5).
func (w *worker) catchUp(ctx context.Context) error {
	from := int64(math.MaxInt64)
	for _, en := range w.alerts {
		if en.State.HaveClosed {
			from = min(from, en.State.LastClosedT)
		}
		w.last = max(w.last, en.State.LastClosedT)
	}
	if from == math.MaxInt64 {
		return nil
	}
	return w.stored(ctx, marketdata.NextBarT(from, w.key.tf, w.in.Session), math.MaxInt64, nil)
}

// stored evaluates the stored closed bars in [from, to), oldest first, as
// late, from the states in past if it is not nil.
func (w *worker) stored(ctx context.Context, from, to int64, past *owed) error {
	// Pages come newest first, as the store returns the newest bars of a
	// range.
	var pages [][]marketdata.Candle
	for from < to {
		cs, err := w.e.cfg.Market.Closed(ctx, marketdata.CandleRange{InstrumentID: w.in.ID, TF: w.key.tf, From: from, To: to, Limit: page})
		if err != nil {
			return fmt.Errorf("stored bars: %w", err)
		}
		if len(cs) > 0 {
			pages = append(pages, cs)
		}
		if len(cs) < page {
			break
		}
		to = cs[0].T
	}
	for _, cs := range slices.Backward(pages) {
		for _, c := range cs {
			u := marketdata.CandleUpdate{
				InstrumentID: w.in.ID, Sub: marketdata.StreamSub{Symbol: w.in.Symbol, TF: w.key.tf},
				T: c.T, O: c.O, H: c.H, L: c.L, C: c.C, V: c.V, Closed: true, Rev: c.Rev,
			}
			if err := w.evaluate(ctx, u, true, time.Time{}, past); err != nil {
				return err
			}
		}
	}
	return nil
}

// backfilled evaluates the bars of a gap the hold did not wait for, once the
// indicators have them: those after the last bar evaluated in order, and
// those of a gap owed from the states before it.
func (w *worker) backfilled(ctx context.Context, g marketdata.Gap) error {
	backfilled := g.Status == marketdata.GapBackfilled
	if backfilled {
		for _, h := range w.handles {
			if err := h.h.Backfilled(ctx, g); err != nil {
				return fmt.Errorf("indicator backfill: %w", err)
			}
		}
	}
	covered := false
	rest := w.owed[:0]
	for _, o := range w.owed {
		from, to := max(o.from, g.From), min(o.to, g.To)
		if from >= to {
			rest = append(rest, o)
			continue
		}
		covered = true
		if !backfilled {
			continue
		}
		if err := w.stored(ctx, from, to, &o); err != nil {
			return err
		}
	}
	w.owed = rest
	if !backfilled {
		return nil
	}
	from := g.From
	if w.last != 0 {
		if next := marketdata.NextBarT(w.last, w.key.tf, w.in.Session); from < next {
			if !covered {
				w.e.cfg.Log.WarnContext(ctx, "bars backfilled before the last bar the alerts evaluated are not evaluated",
					"instrument", w.key.instrument, "tf", w.key.tf.String(), "from", g.From, "to", min(g.To, next))
			}
			from = next
		}
	}
	return w.stored(ctx, from, g.To, nil)
}

// release evaluates the bars backfilled before the held live updates, then
// them.
func (w *worker) release(ctx context.Context, hold []marketdata.CandleUpdate, g *marketdata.Gap) error {
	if g != nil {
		for _, h := range w.handles {
			if err := h.h.Backfilled(ctx, *g); err != nil {
				return fmt.Errorf("indicator backfill: %w", err)
			}
		}
	}
	if err := w.stored(ctx, marketdata.NextBarT(w.last, w.key.tf, w.in.Session), hold[0].T, nil); err != nil {
		return err
	}
	for _, u := range hold {
		if err := w.evaluate(ctx, u, false, time.Time{}, nil); err != nil {
			return err
		}
	}
	return nil
}

// evaluate runs every alert of the series on one update and stores what
// changed: in one transaction on a closed bar or a firing, and otherwise at
// most every checkpointEvery. With past, it runs them from past's states and
// stores only their firings.
func (w *worker) evaluate(ctx context.Context, u marketdata.CandleUpdate, late bool, received time.Time, past *owed) error {
	start := w.e.cfg.Clock.Now()
	now := start.UnixMilli()
	outputs := map[string]indicator.Output{}
	missing := map[string]bool{}
	value := func(op *Operand) (Num, bool) {
		switch op.Kind {
		case Price:
			return Num(u.C), true
		case Value:
			return Num(op.Value), true
		case Line:
			return op.At(u.T), true
		case Indicator:
		}
		k := handleKey(*op)
		out, ok := outputs[k]
		if !ok {
			h := w.handles[k]
			if h == nil || missing[k] {
				return NA, false
			}
			if out, ok = h.h.Value(ctx, u); !ok {
				missing[k] = true
				return NA, false
			}
			outputs[k] = out
		}
		return Num(out[outputIndex(*op)]), true
	}
	c := Commit{States: map[id.ID]State{}, At: now, Generations: make(map[id.ID]int32, len(w.alerts))}
	for a, en := range w.alerts {
		c.Generations[a] = en.Generation
	}
	next := map[id.ID]State{}
	ids := make([]id.ID, 0, len(w.alerts))
	for a := range w.alerts {
		ids = append(ids, a)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	for _, a := range ids {
		en := w.alerts[a]
		state, closes := en.State, w.closes
		if past != nil {
			st, ok := past.states[a]
			if !ok || past.gens[a] != en.Generation || en.State.Done {
				continue
			}
			state, closes = st, past.closes
		} else if en.Expired(start) {
			c.Disable = append(c.Disable, a)
			continue
		}
		v := Values{B: NA, Upper: NA, Ref: NA}
		var ok, okB, okUpper bool
		v.A, ok = value(&en.Condition.A)
		if en.Condition.B != nil {
			v.B, okB = value(en.Condition.B)
			ok = ok && okB
		}
		if en.Condition.Upper != nil {
			v.Upper, okUpper = value(en.Condition.Upper)
			ok = ok && okUpper
		}
		if n := en.Condition.Bars; n > 0 && len(closes) >= n {
			v.Ref = Num(closes[len(closes)-n])
		}
		st, r := Step(en.Condition, en.Policy, en.Rearm.Milliseconds(), state, Update{
			T: u.T, Rev: int32(u.Rev), Closed: u.Closed, Now: now, Values: v, Late: late, Unavailable: !ok,
		})
		if r.Ignored {
			continue
		}
		if past != nil {
			past.states[a] = st
			if past.done[u.T] {
				continue // it fired, if at all, when the hold ended
			}
		} else {
			next[a] = st
		}
		if r.Fire {
			stale, err := w.stale(ctx, en.Owned)
			if err != nil {
				return err
			}
			if stale {
				continue
			}
			c.Events = append(c.Events, Event{ID: id.New(start), Alert: a, BarT: u.T, FiredAt: now, Values: v, Late: r.Late})
			if en.Policy == Once {
				c.Disable = append(c.Disable, a)
			}
		}
	}
	commit := len(c.Events) > 0 || len(c.Disable) > 0 || past == nil && (u.Closed || start.Sub(w.checkpoint) >= checkpointEvery)
	if commit && past == nil {
		for a, en := range w.alerts {
			if st, ok := next[a]; ok {
				c.States[a] = st
			} else if en.dirty {
				c.States[a] = en.State
			}
		}
	}
	if commit {
		if err := w.e.cfg.Repo.Commit(ctx, c); err != nil {
			return fmt.Errorf("commit alert evaluation: %w", err)
		}
	}
	if commit && past == nil {
		w.checkpoint = start
		for _, en := range w.alerts {
			en.dirty = false
		}
	}
	for a, st := range next {
		en := w.alerts[a]
		en.State, en.dirty = st, !commit
	}
	if commit {
		for _, ev := range c.Events {
			w.e.cfg.Metrics.Fired(w.alerts[ev.Alert].Policy, ev.Late)
		}
		// Off the worker at once; the engine then drops them for good.
		for _, a := range c.Disable {
			w.drop(w.alerts[a])
			w.e.Changed(a)
		}
	}
	if past != nil {
		if u.Closed {
			past.closes = append(past.closes, u.C)
		}
	} else if u.Closed {
		if n := len(w.owed); late && n > 0 && w.owed[n-1].from <= u.T && u.T < w.owed[n-1].to {
			w.owed[n-1].done[u.T] = true
		}
		switch {
		case u.T == w.last && len(w.closes) > 0:
			w.closes[len(w.closes)-1] = u.C
		case u.T > w.last:
			w.closes = append(w.closes, u.C)
			if n := len(w.closes); n > MaxBars+1 {
				w.closes = w.closes[n-MaxBars-1:]
			}
			w.last = u.T
		}
	}
	end, lag := w.e.cfg.Clock.Now(), time.Duration(0)
	if !received.IsZero() {
		lag = end.Sub(received)
	}
	w.e.cfg.Metrics.Evaluated(end.Sub(start), lag)
	return nil
}

// stale reports whether an alert on a drawing compares with a shape the
// drawing no longer has, or is on one since deleted, as after a failed
// Redraw, and if so asks for the alert to be reconciled; it must not fire.
func (w *worker) stale(ctx context.Context, o Owned) (bool, error) {
	ref, d := o.Condition.Drawing, w.e.cfg.Drawings
	if ref == nil || d == nil {
		return false, nil
	}
	shape, err := d.Shape(ctx, o.Owner, ref.Layout, ref.ID, o.Instrument)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, fmt.Errorf("drawing of alert %s: %w", o.ID, err)
	}
	c := o.Condition
	if err == nil && c.Draw(shape) == nil && sameCondition(c, o.Condition) {
		return false, nil
	}
	w.e.cfg.Log.WarnContext(ctx, "an alert on a drawing did not fire, as it has drifted from the drawing", "alert", o.ID.String())
	if w.e.cfg.Stale != nil {
		w.e.cfg.Stale(o.Owner)
	}
	return true, nil
}

// operands returns a condition's operands.
func operands(c Condition) []Operand {
	ops := []Operand{c.A}
	for _, o := range []*Operand{c.B, c.Upper} {
		if o != nil {
			ops = append(ops, *o)
		}
	}
	return ops
}

// handleKey names an indicator series by its ID and parameters.
func handleKey(op Operand) string {
	q := url.Values{}
	for k, v := range op.Params {
		q.Set(k, fmt.Sprint(v))
	}
	return op.Indicator + "?" + q.Encode()
}

// outputIndex is an output's place in the indicator's outputs.
func outputIndex(op Operand) int {
	d, _ := indicator.Builtins.Lookup(op.Indicator)
	for i, o := range d.Outputs {
		if o.ID == op.Output {
			return i
		}
	}
	return 0
}
