// SPDX-License-Identifier: AGPL-3.0-only

// Command seedbars stores closed 1m bars of fake:DEMO, up to the last closed
// minute, in a data directory's SQLite database, as if a source had loaded
// them, for the end-to-end and performance tests (docs/perf.md). It writes
// through the store, so the bars are covered as History records them.
package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/fake"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
)

func main() {
	dataDir := flag.String("data-dir", "", "the data directory to seed")
	n := flag.Int("bars", 5000, "how many bars to store")
	flag.Parse()
	if err := seed(context.Background(), *dataDir, *n); err != nil {
		fmt.Fprintln(os.Stderr, "seedbars:", err)
		os.Exit(1)
	}
}

func seed(ctx context.Context, dataDir string, n int) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	store, err := sqlite.Open(ctx, filepath.Join(dataDir, "wickframe.db"))
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	if err := store.Migrate(ctx); err != nil {
		return err
	}
	ins, err := fake.New(fake.Demo(), clock.System{}).Instruments(ctx)
	if err != nil {
		return err
	}
	ins[0].Source = "fake"
	if err := store.UpsertInstruments(ctx, ins); err != nil {
		return err
	}
	demo, err := store.Instrument(ctx, "fake", "DEMO")
	if err != nil {
		return err
	}
	end := clock.System{}.Now().Truncate(time.Minute).UnixMilli()
	from := end - int64(n)*60_000
	rng := rand.New(rand.NewPCG(1, 1)) //nolint:gosec // a reproducible walk, not a secret
	bars := make([]marketdata.Candle, n)
	price := 100.0
	for i := range bars {
		o := price
		price = math.Max(1, price*(1+rng.NormFloat64()*0.002))
		h, l := math.Max(o, price)*(1+rng.Float64()*0.001), math.Min(o, price)*(1-rng.Float64()*0.001)
		bars[i] = marketdata.Candle{
			InstrumentID: demo.ID, TF: marketdata.TF1m, T: from + int64(i)*60_000,
			O: round(o), H: round(h), L: round(l), C: round(price), V: round(1 + rng.Float64()*10),
		}
	}
	if err := store.UpsertCandles(ctx, bars); err != nil {
		return err
	}
	return store.AddCoverage(ctx, marketdata.Series{InstrumentID: demo.ID, TF: marketdata.TF1m}, marketdata.Range{From: from, To: end})
}

// round rounds to the instrument's 0.01 tick.
func round(v float64) float64 { return math.Round(v*100) / 100 }
