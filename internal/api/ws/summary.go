// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

const (
	maxSummaryInstruments = 100 // per summary subscription
	maxSummaryHeld        = 300 // distinct instruments one connection's summaries hold
	summaryInterval       = time.Second
	dayOpenRetry          = 30 * time.Second
	day                   = int64(24 * time.Hour / time.Millisecond)
)

// heldInstruments counts the summary subscriptions of a connection holding
// each instrument.
type heldInstruments struct {
	mu sync.Mutex
	n  map[int32]int
}

// add holds ids, or none and false if the connection would then hold more
// than maxSummaryHeld instruments.
func (h *heldInstruments) add(ids []int32) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	added := 0
	for _, id := range ids {
		if h.n[id] == 0 {
			added++
		}
	}
	if len(h.n)+added > maxSummaryHeld {
		return false
	}
	for _, id := range ids {
		h.n[id]++
	}
	return true
}

func (h *heldInstruments) remove(ids []int32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range ids {
		if h.n[id]--; h.n[id] <= 0 {
			delete(h.n, id)
		}
	}
}

// summaryRow is an instrument of a summary subscription.
type summaryRow struct {
	in       marketdata.Instrument
	candles  *bus.Sub[marketdata.CandleUpdate]
	statuses *bus.Sub[marketdata.StreamState]
}

// subscribeSummary starts a summary subscription and returns the function
// that ends it, or nil after answering the client with an error. An error is
// a failure to read the catalogue.
func (g *Gateway) subscribeSummary(ctx context.Context, c *websocket.Conn, m clientMessage, held *heldInstruments,
	writers *sync.WaitGroup, reject func(code, message string),
) (func(), error) {
	if len(m.Instruments) == 0 || len(m.Instruments) > maxSummaryInstruments {
		reject("limit_exceeded", "a summary lists 1 to 100 instruments")
		return nil, nil
	}
	unknown := []string{}
	var rows []summaryRow
	var ids []int32
	for _, key := range slices.Compact(slices.Sorted(slices.Values(m.Instruments))) {
		in, err := g.instrument(ctx, key)
		if errors.Is(err, marketdata.ErrNotFound) {
			unknown = append(unknown, key)
			continue
		}
		if err != nil {
			return nil, err
		}
		rows, ids = append(rows, summaryRow{in: in}), append(ids, in.ID)
	}
	if !held.add(ids) {
		reject("limit_exceeded", "the summaries of a connection hold at most 300 instruments")
		return nil, nil
	}
	// Subscribed before the series are acquired, so the first updates of a
	// series that starts now reach the client.
	releases := make([]func(), len(rows))
	for i := range rows {
		topic := marketdata.CandleTopic(rows[i].in.ID, marketdata.TF1m)
		rows[i].candles, rows[i].statuses = g.cfg.Hub.Subscribe(topic), g.cfg.Statuses.Subscribe(topic)
		releases[i] = g.cfg.Acquire(rows[i].in, marketdata.TF1m)
	}
	closeSubs := func() {
		for _, r := range rows {
			r.candles.Close()
			r.statuses.Close()
		}
	}
	subCtx, stop := context.WithCancel(ctx)
	end := sync.OnceFunc(func() {
		stop()
		for _, release := range releases {
			release()
		}
		held.remove(ids)
	})
	if g.send(ctx, c, summarySubscribed{"subscribed", m.Sub, 0, unknown}) != nil {
		end()
		closeSubs()
		return nil, nil //nolint:nilerr // the connection failed, which ends its read loop
	}
	writers.Go(func() {
		defer end()
		defer closeSubs()
		err := g.summarise(subCtx, m.Sub, rows, func(msg any) error { return g.send(ctx, c, msg) })
		if errors.Is(err, bus.ErrLagging) {
			_ = c.Close(websocket.StatusTryAgainLater, "client fell behind")
		}
	})
	return end, nil
}

// rowState is what a summary has of an instrument.
type rowState struct {
	t        int64   // newest bar's open time, 0 before one
	c        float64 // its close
	day      int64   // the UTC midnight of the newest bar
	seed     int64   // when the stored bar c came from closed, until a live bar
	open     *float64
	state    string
	changed  bool
	fetching bool
	failedAt time.Time
}

// rowEvent is a change to a row: a bar, a stream state or the day's open.
type rowEvent struct {
	i     int
	u     *marketdata.CandleUpdate
	state marketdata.StreamState
	day   int64
	open  *float64
	last  *marketdata.Candle // a stored bar to show until a live one
	seed  bool               // the end of the row's search for last
}

// summarise sends the rows whose last price, day's open or stream state
// changed, at most once every summaryInterval, until ctx ends or a send
// fails. The first change is sent at once.
func (g *Gateway) summarise(ctx context.Context, sub string, rows []summaryRow, send func(any) error) error {
	var readers sync.WaitGroup
	defer readers.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan rowEvent)
	errc := make(chan error, 2*len(rows))
	emit := func(e rowEvent) {
		select {
		case events <- e:
		case <-ctx.Done():
		}
	}
	for i, r := range rows {
		readers.Go(func() {
			errc <- each(ctx, r.candles, func(u marketdata.CandleUpdate) { emit(rowEvent{i: i, u: &u}) })
		})
		readers.Go(func() {
			errc <- each(ctx, r.statuses, func(st marketdata.StreamState) { emit(rowEvent{i: i, state: st}) })
		})
	}
	states := make([]rowState, len(rows))
	now := g.cfg.Clock.Now()
	for i, r := range rows {
		readers.Go(func() {
			// A failure leaves the row to its first live bar.
			e := rowEvent{i: i, seed: true}
			if last, ok, err := g.cfg.Last(ctx, r.in, now.Add(-24*time.Hour).UnixMilli()); err == nil && ok {
				e.last = &last
			}
			emit(e)
		})
	}
	// Day opens wait for every seed, so on a slow source the prices come first.
	seeding := len(rows)
	fetchOpen := func(i int) {
		s := &states[i]
		if seeding > 0 || s.open != nil || s.t == 0 || s.fetching || g.cfg.Clock.Now().Sub(s.failedAt) < dayOpenRetry {
			return
		}
		s.fetching = true
		in, d := rows[i].in, s.day
		readers.Go(func() {
			open, ok, err := g.cfg.DayOpen(ctx, in, d)
			e := rowEvent{i: i, day: d}
			if err == nil && ok {
				e.open = &open
			}
			emit(e)
		})
	}
	var flush <-chan time.Time
	var sent time.Time
	seq := int64(1)
	for {
		select {
		case err := <-errc:
			return err
		case e := <-events:
			s := &states[e.i]
			switch {
			case e.u != nil:
				if e.u.T < s.t {
					continue
				}
				s.t, s.c, s.seed = e.u.T, e.u.C, 0
				if d := e.u.T - e.u.T%day; d != s.day {
					s.day, s.open, s.failedAt = d, nil, time.Time{}
				}
			case e.seed:
				if seeding--; seeding == 0 {
					for i := range rows {
						fetchOpen(i)
					}
				}
				if e.last == nil || s.t != 0 {
					continue
				}
				length, _ := marketdata.BarLength(e.last.TF)
				s.t, s.c, s.seed = e.last.T, e.last.C, e.last.T+length.Milliseconds()
				// A bar from before today has no part in today's change.
				s.day = max(s.t-s.t%day, now.UnixMilli()-now.UnixMilli()%day)
			case e.state != "":
				s.state = string(e.state)
			default:
				s.fetching = false
				if e.day != s.day {
					fetchOpen(e.i) // the day changed while this one's open was asked for
					continue
				}
				if e.open == nil {
					s.failedAt = g.cfg.Clock.Now()
					continue
				}
				s.open = e.open
			}
			fetchOpen(e.i)
			s.changed = true
			if flush == nil {
				flush = time.After(max(0, summaryInterval-g.cfg.Clock.Now().Sub(sent)))
			}
		case <-flush:
			flush = nil
			var items []summaryItem
			for i := range states {
				s := &states[i]
				if !s.changed {
					continue
				}
				s.changed = false
				items = append(items, summaryItem{Instrument: rows[i].in.Key(), T: s.t, C: s.c, O: s.open, State: s.state, Seed: s.seed})
			}
			if send(summaryMessage{"summary", sub, seq, items}) != nil {
				return nil
			}
			seq++
			sent = g.cfg.Clock.Now()
		}
	}
}

func each[T any](ctx context.Context, sub *bus.Sub[T], f func(T)) error {
	for {
		v, err := sub.Next(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the caller only tests for ErrLagging
		}
		f(v)
	}
}

type summarySubscribed struct {
	Type    string   `json:"type"`
	Sub     string   `json:"sub"`
	Seq     int64    `json:"seq"`
	Unknown []string `json:"unknown,omitempty"`
}

type summaryMessage struct {
	Type  string        `json:"type"`
	Sub   string        `json:"sub"`
	Seq   int64         `json:"seq"`
	Items []summaryItem `json:"items"`
}

// summaryItem is a row's state: its newest 1m bar's open time and close, the
// day's open, null until known, and its stream's state.
type summaryItem struct {
	Instrument string   `json:"instrument"`
	T          int64    `json:"t,omitzero"`
	C          float64  `json:"c,omitzero"`
	O          *float64 `json:"o"`
	State      string   `json:"state,omitzero"`
	Seed       int64    `json:"seed,omitzero"`
}
