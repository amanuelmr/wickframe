// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/race"
)

// HistoryRepository is the storage the history path reads.
type HistoryRepository interface {
	marketdata.InstrumentRepository
	marketdata.CandleRepository
	marketdata.HistoryStore
}

const (
	historyBars   = 5000
	historyBudget = 50 * time.Millisecond // NFR-PERF-07, p95
	// historyCIBudget allows for shared CI runners, whose noisy neighbours
	// and containerised PostgreSQL make reads several times slower;
	// docs/perf.md records the numbers measured there.
	historyCIBudget = 3 * historyBudget
	historyReads    = 50
)

// cachedSource is a source whose history is all stored, so asking it is a bug.
type cachedSource struct{ marketdata.Connector }

func (cachedSource) Info() marketdata.ConnectorInfo {
	return marketdata.ConnectorInfo{ID: "fake", NativeTimeframes: []marketdata.Timeframe{marketdata.TF1m}}
}

func (cachedSource) History(_ context.Context, r marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	return nil, fmt.Errorf("asked the source for stored history %+v", r)
}

// readHistory stores and covers one more closed 1m bar than the 5,000 read,
// as the candles API reads one more to tell whether there are older ones,
// and returns a read of them through History.Candles as that API makes it.
func readHistory(tb testing.TB, repo HistoryRepository) func() (marketdata.Page, error) {
	tb.Helper()
	ctx := context.Background()
	in := instrument("fake", "DEMO", "DEMO", marketdata.KindCryptoSpot)
	if err := repo.UpsertInstruments(ctx, []marketdata.Instrument{in}); err != nil {
		tb.Fatal(err)
	}
	in, err := repo.Instrument(ctx, "fake", "DEMO")
	if err != nil {
		tb.Fatal(err)
	}
	now := time.UnixMilli(T0).Add((historyBars + 1) * time.Minute)
	bars := make([]marketdata.Candle, historyBars+1)
	for i := range bars {
		bars[i] = marketdata.Candle{InstrumentID: in.ID, TF: marketdata.TF1m, T: T0 + int64(i)*60_000, O: 100, H: 101, L: 99, C: 100.5, V: 2}
	}
	if err := repo.UpsertCandles(ctx, bars); err != nil {
		tb.Fatal(err)
	}
	covered := marketdata.Range{From: T0, To: now.UnixMilli()}
	if err := repo.AddCoverage(ctx, marketdata.Series{InstrumentID: in.ID, TF: marketdata.TF1m}, covered); err != nil {
		tb.Fatal(err)
	}
	h := marketdata.NewHistory(repo, repo, clock.NewFake(now), marketdata.ConnectorMap{"fake": cachedSource{}})
	return func() (marketdata.Page, error) {
		return h.Candles(ctx, in, marketdata.TF1m, marketdata.Range{From: 0, To: now.UnixMilli()}, historyBars+1)
	}
}

// TestHistoryReads checks NFR-PERF-07: reading 5,000 stored 1m bars through
// the history path takes at most 50 ms at the 95th percentile, or the CI
// budget on CI. Under the race detector it only reports the time.
// newRepo must return an empty, migrated store.
func TestHistoryReads(t *testing.T, newRepo func(t *testing.T) HistoryRepository) {
	read := readHistory(t, newRepo(t))
	took := make([]time.Duration, historyReads)
	if race.Enabled {
		took = took[:5]
	}
	var wall clock.System
	for i := range took {
		start := wall.Now()
		p, err := read()
		took[i] = wall.Now().Sub(start)
		if err != nil || len(p.Candles) != historyBars+1 {
			t.Fatalf("read %d: %d bars, %v; want %d", i, len(p.Candles), err, historyBars+1)
		}
	}
	slices.Sort(took)
	p50, p95 := took[len(took)/2], took[len(took)*95/100-1]
	budget := historyBudget
	if os.Getenv("CI") != "" {
		budget = historyCIBudget
	}
	t.Logf("NFR-PERF-07: %d bars, %d reads: p50 %v, p95 %v (budget %v)", historyBars, len(took), p50, p95, budget)
	if p95 > budget && !race.Enabled {
		t.Errorf("p95 %v, want at most %v", p95, budget)
	}
}

// BenchmarkHistoryReads reads 5,000 stored 1m bars through the history path.
// repo must be an empty, migrated store.
func BenchmarkHistoryReads(b *testing.B, repo HistoryRepository) {
	read := readHistory(b, repo)
	for b.Loop() {
		if _, err := read(); err != nil {
			b.Fatal(err)
		}
	}
}
