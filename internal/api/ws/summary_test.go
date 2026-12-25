// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

const today = int64(1_767_225_600_000) // a UTC midnight

// numbered also knows many:<n> as instrument 100+n.
type numbered struct{ catalogue }

func (n numbered) Instrument(ctx context.Context, source, symbol string) (marketdata.Instrument, error) {
	if i, err := strconv.Atoi(symbol); source == "many" && err == nil {
		return marketdata.Instrument{ID: int32(100 + i), Source: source, Symbol: symbol}, nil //nolint:gosec // a small test number
	}
	return n.catalogue.Instrument(ctx, source, symbol)
}

func summaryConfig() Config {
	cfg := config(clock.System{})
	cfg.Instruments = numbered{}
	cfg.DayOpen = func(_ context.Context, in marketdata.Instrument, day int64) (float64, bool, error) {
		return 100, in.ID == 1 && day == today, nil
	}
	cfg.Last = func(context.Context, marketdata.Instrument, int64) (marketdata.Candle, bool, error) {
		return marketdata.Candle{}, false, nil
	}
	return cfg
}

// holdDayOpen makes cfg's day opens wait until the returned function is
// called, so a test sees the price's summary before the open's.
func holdDayOpen(cfg *Config) func() {
	known, dayOpen := make(chan struct{}), cfg.DayOpen
	cfg.DayOpen = func(ctx context.Context, in marketdata.Instrument, day int64) (float64, bool, error) {
		<-known
		return dayOpen(ctx, in, day)
	}
	return sync.OnceFunc(func() { close(known) })
}

func summarySub(sub string, keys ...string) string {
	b, _ := json.Marshal(keys)
	return fmt.Sprintf(`{"type":"subscribe","sub":%q,"channel":"summary","instruments":%s}`, sub, b)
}

func many(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("many:%d", i))
	}
	return out
}

func TestASummarySendsThePriceAtOnceThenTheDaysOpenAtMostOnceASecond(t *testing.T) {
	cfg := summaryConfig()
	release := holdDayOpen(&cfg)
	url, _ := serveGateway(t, cfg)
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: today + 120_000, O: 109, H: 110, L: 109, C: 110})
	c := dial(t, url, Protocol)

	write(t, c, summarySub("s1", "fake:DEMO", "x:Y", "fake:DEMO"))
	expect(t, c, `{"type":"subscribed","sub":"s1","seq":0,"unknown":["x:Y"]}`)
	expect(t, c, `{"type":"summary","sub":"s1","seq":1,"items":[{"instrument":"fake:DEMO","t":1767225720000,"c":110,"o":null}]}`)
	first := time.Now()
	release()
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: today + 120_000, O: 109, H: 111, L: 109, C: 111})
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: today + 120_000, O: 109, H: 112, L: 109, C: 112})
	expect(t, c, `{"type":"summary","sub":"s1","seq":2,"items":[{"instrument":"fake:DEMO","t":1767225720000,"c":112,"o":100}]}`)
	if gap := time.Since(first); gap < summaryInterval-50*time.Millisecond {
		t.Errorf("second summary after %v, want at most one a second", gap)
	}
}

func TestASummaryCarriesTheStreamStateAndForgetsTheOpenOnANewDay(t *testing.T) {
	cfg := summaryConfig()
	release := holdDayOpen(&cfg)
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	write(t, c, summarySub("s1", "fake:DEMO"))
	expect(t, c, `{"type":"subscribed","sub":"s1","seq":0}`)
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: today, O: 1, H: 1, L: 1, C: 1})
	expect(t, c, `{"type":"summary","sub":"s1","seq":1,"items":[{"instrument":"fake:DEMO","t":1767225600000,"c":1,"o":null}]}`)
	release()
	expect(t, c, `{"type":"summary","sub":"s1","seq":2,"items":[{"instrument":"fake:DEMO","t":1767225600000,"c":1,"o":100}]}`)
	cfg.Statuses.Publish(demo, marketdata.StreamDisconnected)
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: today + day, O: 2, H: 2, L: 2, C: 2})
	expect(t, c, `{"type":"summary","sub":"s1","seq":3,"items":[{"instrument":"fake:DEMO","t":1767312000000,"c":2,"o":null,"state":"disconnected"}]}`)
}

func TestASummarySeedsEachPriceFromAStoredBarUntilALiveOneArrives(t *testing.T) {
	cfg := summaryConfig()
	cfg.Last = func(_ context.Context, in marketdata.Instrument, since int64) (marketdata.Candle, bool, error) {
		if time.Since(time.UnixMilli(since)) < 24*time.Hour-time.Minute {
			t.Errorf("Last since %v, want a day back", time.UnixMilli(since))
		}
		return marketdata.Candle{TF: marketdata.TF5m, T: today, C: 50}, in.ID == 1, nil
	}
	var mu sync.Mutex
	var asked []int64
	dayOpen := cfg.DayOpen
	cfg.DayOpen = func(ctx context.Context, in marketdata.Instrument, d int64) (float64, bool, error) {
		mu.Lock()
		asked = append(asked, d)
		mu.Unlock()
		return dayOpen(ctx, in, d)
	}
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	write(t, c, summarySub("s1", "fake:DEMO"))
	expect(t, c, `{"type":"subscribed","sub":"s1","seq":0}`)
	// Its 5m bar closed at 00:05; the seed's day is long past, so no open.
	expect(t, c, `{"type":"summary","sub":"s1","seq":1,"items":[{"instrument":"fake:DEMO","t":1767225600000,"c":50,"o":null,"seed":1767225900000}]}`)
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: today + 600_000, O: 51, H: 51, L: 51, C: 51})
	expect(t, c, `{"type":"summary","sub":"s1","seq":2,"items":[{"instrument":"fake:DEMO","t":1767226200000,"c":51,"o":100}]}`)
	mu.Lock()
	defer mu.Unlock()
	if now := time.Now().UnixMilli(); len(asked) == 0 || asked[0] != now-now%day {
		t.Errorf("asked for the opens of %v, the seeded price's first, want today's", asked)
	}
}

func TestADayOpenIsAskedForAgainWhenTheDayChangedWhileItWasAskedFor(t *testing.T) {
	cfg := summaryConfig()
	cfg.Last = func(context.Context, marketdata.Instrument, int64) (marketdata.Candle, bool, error) {
		return marketdata.Candle{TF: marketdata.TF5m, T: today, C: 50}, true, nil
	}
	stale, dayOpen := make(chan struct{}), cfg.DayOpen
	cfg.DayOpen = func(ctx context.Context, in marketdata.Instrument, d int64) (float64, bool, error) {
		if d != today {
			select {
			case <-stale:
			case <-ctx.Done():
			}
		}
		return dayOpen(ctx, in, d)
	}
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	write(t, c, summarySub("s1", "fake:DEMO"))
	expect(t, c, `{"type":"subscribed","sub":"s1","seq":0}`)
	expect(t, c, `{"type":"summary","sub":"s1","seq":1,"items":[{"instrument":"fake:DEMO","t":1767225600000,"c":50,"o":null,"seed":1767225900000}]}`)
	// The seed's day is today in real time, whose open is still being asked for
	// when this bar's day takes over.
	cfg.Hub.PublishConflatable(demo, marketdata.CandleUpdate{T: today + 600_000, O: 51, H: 51, L: 51, C: 51})
	expect(t, c, `{"type":"summary","sub":"s1","seq":2,"items":[{"instrument":"fake:DEMO","t":1767226200000,"c":51,"o":null}]}`)
	close(stale)
	expect(t, c, `{"type":"summary","sub":"s1","seq":3,"items":[{"instrument":"fake:DEMO","t":1767226200000,"c":51,"o":100}]}`)
}

func TestASummaryAsksForDayOpensOnlyOnceEveryPriceIsSeeded(t *testing.T) {
	cfg := summaryConfig()
	slow := make(chan struct{})
	cfg.Last = func(ctx context.Context, in marketdata.Instrument, _ int64) (marketdata.Candle, bool, error) {
		if in.ID != 1 {
			select {
			case <-slow:
			case <-ctx.Done():
				return marketdata.Candle{}, false, ctx.Err()
			}
		}
		return marketdata.Candle{TF: marketdata.TF1m, T: today, C: 50}, true, nil
	}
	asked := make(chan int32, 2)
	cfg.DayOpen = func(_ context.Context, in marketdata.Instrument, _ int64) (float64, bool, error) {
		asked <- in.ID
		return 0, false, nil
	}
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	write(t, c, summarySub("s1", "fake:DEMO", "many:1"))
	expect(t, c, `{"type":"subscribed","sub":"s1","seq":0}`)
	expect(t, c, `{"type":"summary","sub":"s1","seq":1,"items":[{"instrument":"fake:DEMO","t":1767225600000,"c":50,"o":null,"seed":1767225660000}]}`)
	select {
	case id := <-asked:
		t.Fatalf("asked for %d's open while a price was still being seeded", id)
	case <-time.After(100 * time.Millisecond):
	}
	close(slow)
	for range 2 {
		select {
		case <-asked:
		case <-time.After(time.Second):
			t.Fatal("no day open asked for once every price was seeded")
		}
	}
}

func TestSummaryLimitsTheInstrumentsASubscriptionAndAConnectionHold(t *testing.T) {
	url, _ := serveGateway(t, summaryConfig())
	c := dial(t, url, Protocol)
	write(t, c, summarySub("big", many(0, 101)...))
	expect(t, c, `{"type":"error","sub":"big","code":"limit_exceeded","message":"a summary lists 1 to 100 instruments"}`)
	for i := range 3 {
		write(t, c, summarySub(fmt.Sprint("s", i), many(100*i, 100*i+100)...))
		expect(t, c, fmt.Sprintf(`{"type":"subscribed","sub":"s%d","seq":0}`, i))
	}
	// Instruments already held cost nothing more; a new one is refused and
	// changes nothing.
	write(t, c, summarySub("again", "many:5", "many:250"))
	expect(t, c, `{"type":"subscribed","sub":"again","seq":0}`)
	write(t, c, summarySub("over", "many:5", "many:300"))
	expect(t, c, `{"type":"error","sub":"over","code":"limit_exceeded","message":"the summaries of a connection hold at most 300 instruments"}`)
	write(t, c, `{"type":"unsubscribe","sub":"over"}`)
	expect(t, c, `{"type":"error","sub":"over","code":"invalid_message","message":"no subscription over"}`)
	write(t, c, `{"type":"unsubscribe","sub":"s0"}`)
	write(t, c, summarySub("over", "many:5", "many:300"))
	expect(t, c, `{"type":"subscribed","sub":"over","seq":0}`)
}

func TestASummaryReplacedByAnOverlappingOneKeepsHoldingTheSharedSeries(t *testing.T) {
	cfg := summaryConfig()
	var mu sync.Mutex
	held, low := 0, 1
	cfg.Acquire = func(in marketdata.Instrument, tf marketdata.Timeframe) func() {
		if in.Key() != "fake:DEMO" || tf != marketdata.TF1m {
			return func() {}
		}
		mu.Lock()
		held++
		mu.Unlock()
		return func() {
			mu.Lock()
			held--
			low = min(low, held)
			mu.Unlock()
		}
	}
	url, _ := serveGateway(t, cfg)
	c := dial(t, url, Protocol)
	write(t, c, summarySub("s1", "fake:DEMO", "fake:BROKEN"))
	expect(t, c, `{"type":"subscribed","sub":"s1","seq":0}`)
	// The client subscribes the new set, then unsubscribes the old one.
	write(t, c, summarySub("s2", "fake:DEMO"))
	expect(t, c, `{"type":"subscribed","sub":"s2","seq":0}`)
	write(t, c, `{"type":"unsubscribe","sub":"s1"}`)
	roundTrip(t, c)
	mu.Lock()
	if held != 1 || low != 1 {
		t.Errorf("held = %d, lowest = %d; want the series held throughout", held, low)
	}
	mu.Unlock()
	write(t, c, `{"type":"unsubscribe","sub":"s2"}`)
	roundTrip(t, c)
	mu.Lock()
	defer mu.Unlock()
	if held != 0 {
		t.Errorf("held = %d after both ended, want 0", held)
	}
}
