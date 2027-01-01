// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"context"
	"log/slog"
	"math"
	"math/rand/v2"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// chartClient keeps what a chart shows of each indicator as the stitcher
// does: values for the newest bar and later, and a reload of every series
// after a backfill.
type chartClient struct {
	t      *testing.T
	ctx    context.Context
	c      *cache.Cache
	specs  []indicatorSpec
	mu     sync.Mutex
	lastT  int64
	values map[string]map[int64]float64
	// backfilled is closed when the first backfilled message arrives.
	backfilled chan struct{}
}

func (cl *chartClient) reload() {
	for _, spec := range cl.specs {
		page, outs, _, err := cl.c.Series(cl.ctx, demoInstrument, marketdata.TF1m, marketdata.Raw, spec.ID, spec.Params,
			marketdata.Range{To: math.MaxInt64}, 2000)
		if err != nil {
			cl.t.Errorf("reload %s: %v", spec.Key, err)
			return
		}
		cl.values[spec.Key] = make(map[int64]float64)
		for i, b := range page.Candles {
			cl.values[spec.Key][b.T] = outs[i][0]
			cl.lastT = b.T
		}
	}
}

func (cl *chartClient) receive(msg any) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	switch m := msg.(type) {
	case candle:
		cl.lastT = max(cl.lastT, m.T)
	case indicatorMessage:
		if m.T >= cl.lastT {
			for _, v := range m.Values {
				cl.values[m.Key][m.T] = math.NaN()
				if v != nil {
					cl.values[m.Key][m.T] = *v
				}
			}
		}
	case backfilled:
		cl.reload()
		select {
		case <-cl.backfilled:
		default:
			close(cl.backfilled)
		}
	}
}

var demoInstrument = marketdata.Instrument{ID: 1, Source: "fake", Symbol: "DEMO", Status: marketdata.StatusActive}

func TestAClientEndsWithTheReplayedValuesAfterABackfillRacesALiveClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const minute = 60_000
		rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a reproducible walk, not a secret
		closes := make([]float64, 6044)
		price := 100.0
		for i := range closes {
			price *= 1 + rng.NormFloat64()/100
			closes[i] = price
		}
		store := &candleStore{}
		for i := range 5000 {
			store.add(int64(i)*minute, closes[i])
		}
		hub, gaps := bus.New[marketdata.CandleUpdate](), bus.New[marketdata.Gap]()
		history := marketdata.NewHistory(store, noGaps{}, clock.System{}, nil)
		c := cache.New(cache.Registry(indicator.Builtins), store, history, hub, gaps, bus.New[cache.Event](), slog.New(slog.DiscardHandler))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { _ = c.Run(ctx) }()

		specs := []indicatorSpec{
			{"sma", "sma", map[string]any{"length": 20}},
			{"ema", "ema", map[string]any{"length": 50}},
			{"rsi", "rsi", map[string]any{"length": 14}},
		}
		inds := make([]subIndicator, 0, len(specs))
		for _, spec := range specs {
			h, err := c.Acquire(ctx, demoInstrument, marketdata.TF1m, marketdata.Raw, spec.ID, spec.Params)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Release()
			inds = append(inds, subIndicator{spec.Key, h})
		}
		candles, backfills := hub.Subscribe(demo), gaps.SubscribeLossless(demo)
		synctest.Wait()
		cl := &chartClient{t: t, ctx: ctx, c: c, specs: specs, values: map[string]map[int64]float64{}, backfilled: make(chan struct{})}
		cl.reload()

		// Bar 6042, the first closed after the outage, gets values without
		// the missed bars. The first is delayed between its read and its
		// send, as a writer can be, until the backfill has been sent.
		const resumed = 6042
		var delayed bool
		go func() {
			_ = stream(ctx, "s", "fake", candles, backfills, bus.New[marketdata.StreamState]().Subscribe(demo), inds, func(msg any) error {
				if m, ok := msg.(indicatorMessage); ok && m.T == resumed*minute && !delayed {
					delayed = true
					select {
					case <-cl.backfilled:
					case <-time.After(time.Second):
					}
				}
				cl.receive(msg)
				return nil
			})
		}()

		closeBar := func(i int) {
			hub.Publish(demo, marketdata.CandleUpdate{
				InstrumentID: 1, Sub: marketdata.StreamSub{Symbol: "DEMO", TF: marketdata.TF1m},
				T: int64(i) * minute, O: closes[i], H: closes[i], L: closes[i], C: closes[i], Closed: true,
			})
		}
		for i := 5000; i < 5950; i++ {
			store.add(int64(i)*minute, closes[i])
			closeBar(i)
			synctest.Wait()
		}
		// The stream misses bars 5950 to 6041. Merging them grows the ring
		// past a snapshot, and the next close trims it.
		store.add(resumed*minute, closes[resumed])
		closeBar(resumed)
		synctest.Wait()
		for i := 5950; i < resumed; i++ {
			store.add(int64(i)*minute, closes[i])
		}
		store.slow = 5950 * minute
		gaps.Publish(demo, marketdata.Gap{Range: marketdata.Range{From: 5950 * minute, To: resumed * minute}, Status: marketdata.GapBackfilled})
		// The next bar closes while the gap is applied, and is stored the
		// persister's 250 ms later.
		closeBar(resumed + 1)
		go func() {
			time.Sleep(250 * time.Millisecond)
			store.add((resumed+1)*minute, closes[resumed+1])
		}()
		time.Sleep(5 * time.Second)
		synctest.Wait()

		if !delayed {
			t.Fatal("no value of the resumed bar was sent")
		}
		for _, spec := range specs {
			ind, _ := indicator.Builtins.New(spec.ID, spec.Params)
			want := map[int64]float64{}
			for i, c := range closes {
				want[int64(i)*minute] = ind.Close(marketdata.Candle{T: int64(i) * minute, O: c, H: c, L: c, C: c})[0]
			}
			got := cl.values[spec.Key]
			if len(got) < 2000 {
				t.Errorf("%s: the client has %d values, want at least 2000", spec.Key, len(got))
			}
			for bt, v := range got {
				if w := want[bt]; v != w && !(math.IsNaN(v) && math.IsNaN(w)) {
					t.Errorf("%s at bar %d = %v, want %v", spec.Key, bt/minute, v, w)
				}
			}
		}
	})
}
