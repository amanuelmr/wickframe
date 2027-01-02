// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// withIndicators gives cfg a running indicator cache over store.
func withIndicators(t *testing.T, cfg *Config, store *candleStore) *cache.Cache {
	t.Helper()
	history := marketdata.NewHistory(store, noGaps{}, clock.System{}, nil)
	c := cache.New(cache.Registry(indicator.Builtins), store, history, cfg.Hub, cfg.Backfills, bus.New[cache.Event](), slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	cfg.Indicators = c
	return c
}

// candleStore holds the demo 1m series, whose closes are 1, 2 and 3 up to
// lastClosedT.
// noGaps is the coverage and gaps of a store without sources.
type noGaps struct{ marketdata.HistoryStore }

func (noGaps) UnrecoverableGaps(context.Context, marketdata.Series, marketdata.Range) ([]marketdata.Gap, error) {
	return nil, nil
}

type candleStore struct {
	marketdata.CandleRepository
	mu   sync.Mutex
	bars []marketdata.Candle
	slow int64 // a read from this time takes a while
}

func newCandleStore() *candleStore {
	s := &candleStore{}
	for i := range 3 {
		s.add(int64(i)*60_000, float64(i+1))
	}
	return s
}

func (s *candleStore) add(t int64, c float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, _ := slices.BinarySearchFunc(s.bars, t, func(b marketdata.Candle, t int64) int { return cmp.Compare(b.T, t) })
	s.bars = slices.Insert(s.bars, i, marketdata.Candle{InstrumentID: 1, TF: marketdata.TF1m, T: t, O: c, H: c, L: c, C: c})
}

func (s *candleStore) Candles(_ context.Context, r marketdata.CandleRange) ([]marketdata.Candle, error) {
	if r.From == s.slow {
		time.Sleep(50 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []marketdata.Candle
	for _, b := range s.bars {
		if r.InstrumentID == 1 && r.TF == marketdata.TF1m && b.T >= r.From && b.T < r.To {
			out = append(out, b)
		}
	}
	return out[max(0, len(out)-r.Limit):], nil
}

const subscribeSMAs = `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"1m",
	"indicators":[{"key":"fast","id":"sma","params":{"length":2}},{"key":"slow","id":"sma","params":{"length":10}}]}`

func TestEachCandleIsFollowedByItsIndicatorValues(t *testing.T) {
	cfg := config(clock.System{})
	indicators := withIndicators(t, &cfg, newCandleStore())
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	write(t, c, subscribeSMAs)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)

	cfg.Hub.Publish(demo, marketdata.CandleUpdate{T: 180_000, O: 5, H: 5, L: 5, C: 5, Closed: true})
	expect(t, c, `{"type":"candle","sub":"c1","seq":1,"t":180000,"o":5,"h":5,"l":5,"c":5,"v":0,"state":"closed","rev":0}`)
	expect(t, c, `{"type":"indicator","sub":"c1","seq":2,"key":"fast","t":180000,"values":{"sma":4},"state":"closed"}`)
	expect(t, c, `{"type":"indicator","sub":"c1","seq":3,"key":"slow","t":180000,"values":{"sma":null},"state":"closed"}`)
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: 240_000, O: 7, H: 7, L: 7, C: 7})
	expect(t, c, `{"type":"candle","sub":"c1","seq":4,"t":240000,"o":7,"h":7,"l":7,"c":7,"v":0,"state":"forming","rev":0}`)
	expect(t, c, `{"type":"indicator","sub":"c1","seq":5,"key":"fast","t":240000,"values":{"sma":6},"state":"forming"}`)
	expect(t, c, `{"type":"indicator","sub":"c1","seq":6,"key":"slow","t":240000,"values":{"sma":null},"state":"forming"}`)

	key, _, _, _ := indicators.Resolve(t.Context(), marketdata.Instrument{ID: 1, Source: "fake", Symbol: "DEMO"}, marketdata.TF1m, marketdata.Raw, "sma", map[string]any{"length": 2})
	if n, _ := indicators.Users(key); n != 1 {
		t.Fatalf("users = %d, want 1", n)
	}
	write(t, c, `{"type":"unsubscribe","sub":"c1"}`)
	roundTrip(t, c)
	if n, _ := indicators.Users(key); n != 0 {
		t.Fatalf("users after unsubscribe = %d, want 0", n)
	}
}

func TestABackfillReachesTheIndicatorsBeforeTheClient(t *testing.T) {
	cfg := config(clock.System{})
	store := newCandleStore()
	indicators := withIndicators(t, &cfg, store)
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	write(t, c, subscribeSMAs)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)
	cfg.Hub.Publish(demo, marketdata.CandleUpdate{T: 240_000, O: 9, H: 9, L: 9, C: 9, Closed: true})
	expect(t, c, `{"type":"candle","sub":"c1","seq":1,"t":240000,"o":9,"h":9,"l":9,"c":9,"v":0,"state":"closed","rev":0}`)
	expect(t, c, `{"type":"indicator","sub":"c1","seq":2,"key":"fast","t":240000,"values":{"sma":6},"state":"closed"}`)
	expect(t, c, `{"type":"indicator","sub":"c1","seq":3,"key":"slow","t":240000,"values":{"sma":null},"state":"closed"}`)

	// The persister has stored the live bar, and gap tracking stores the
	// recovered one before it publishes the gap.
	store.add(240_000, 9)
	store.add(180_000, 5)
	// The cache applies the gap from its own subscription as well, so a slow
	// read keeps that from hiding a gateway that does not wait for it.
	store.slow = 180_000
	cfg.Backfills.Publish(demo, marketdata.Gap{Range: marketdata.Range{From: 180_000, To: 240_000}, Status: marketdata.GapBackfilled})
	expect(t, c, `{"type":"backfilled","sub":"c1","from":180000,"to":240000}`)
	_, outs, _, err := indicators.Series(t.Context(), marketdata.Instrument{ID: 1, Source: "fake", Symbol: "DEMO"}, marketdata.TF1m, marketdata.Raw, "sma",
		map[string]any{"length": 2}, marketdata.Range{From: 240_000, To: 240_001}, 1)
	if err != nil || len(outs) != 1 || outs[0][0] != 7 {
		t.Fatalf("SMA at 240000 after the backfill = %v, %v; want 7", outs, err)
	}
}

func TestInvalidIndicatorsAreRejectedNamingTheirKey(t *testing.T) {
	cfg := config(clock.System{})
	withIndicators(t, &cfg, newCandleStore())
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	sub := func(indicators string) string {
		return `{"type":"subscribe","sub":"s","channel":"candles","instrument":"fake:DEMO","tf":"1m","indicators":[` + indicators + `]}`
	}
	eleven := make([]string, 11)
	for i := range eleven {
		eleven[i] = fmt.Sprintf(`{"key":"k%d","id":"sma"}`, i)
	}
	for _, tt := range []struct{ indicators, code, message string }{
		{strings.Join(eleven, ","), "limit_exceeded", "at most 10 indicators per subscription"},
		{`{"key":"a","id":"sma"},{"key":"b","id":"nope"}`, "invalid_message", `indicator b: unknown indicator: "nope"`},
		{`{"key":"a","id":"sma","params":{"length":0}}`, "invalid_message", "indicator a: param length: 0 is outside [1, 1000]"},
		{`{"key":"a","id":"sma"},{"key":"a","id":"ema"}`, "invalid_message", "each indicator needs a unique key"},
	} {
		write(t, c, sub(tt.indicators))
		expect(t, c, `{"type":"error","sub":"s","code":"`+tt.code+`","message":`+fmt.Sprintf("%q", tt.message)+`}`)
	}
}
