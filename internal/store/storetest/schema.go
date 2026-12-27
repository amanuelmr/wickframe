// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"context"
	"slices"
	"testing"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// Schema is a store's migrations.
type Schema interface {
	Migrate(ctx context.Context) error
	SchemaVersions(ctx context.Context) (current, newest int64, err error)
}

// TestSchema runs the schema version contract. open must return a fresh,
// unmigrated store.
func TestSchema(t *testing.T, open func(t *testing.T) Schema) {
	s := open(t)
	current, newest, err := s.SchemaVersions(t.Context())
	if err != nil || current != 0 || newest < 8 {
		t.Fatalf("versions of an empty database = %d, %d, %v; want 0 and the newest migration", current, newest, err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if now, again, err := s.SchemaVersions(t.Context()); err != nil || now != newest || again != newest {
		t.Errorf("versions after migrating = %d, %d, %v; want both %d", now, again, err, newest)
	}
}

// SessionHoursStore is a store that can migrate to a given version.
type SessionHoursStore interface {
	MigrateTo(ctx context.Context, version int64) error
	Migrate(ctx context.Context) error
	marketdata.InstrumentRepository
	marketdata.CandleRepository
	marketdata.CoverageRepository
}

// TestSessionHoursMigration checks migration 16: it deletes the cached source
// bars of 1h to 12h, with their coverage, of instruments in a session market,
// and keeps imported bars and every other timeframe and instrument. open must
// return a fresh, unmigrated store.
func TestSessionHoursMigration(t *testing.T, open func(t *testing.T) SessionHoursStore) {
	s, ctx := open(t), t.Context()
	if err := s.MigrateTo(ctx, 15); err != nil {
		t.Fatal(err)
	}
	stock := instrument("alpaca", "AAPL", "AAPL", marketdata.KindEquity)
	stock.Session = "us_equities"
	extended := instrument("alpaca", "SPY", "SPY", marketdata.KindEquity)
	extended.Session = "us_equities_extended"
	crypto := instrument("binance", "BTCUSDT", "BTC/USDT", marketdata.KindCryptoSpot)
	if err := s.UpsertInstruments(ctx, []marketdata.Instrument{stock, extended, crypto}); err != nil {
		t.Fatal(err)
	}
	id := map[string]int32{}
	for _, in := range []marketdata.Instrument{stock, extended, crypto} {
		got, err := s.Instrument(ctx, in.Source, in.Symbol)
		if err != nil {
			t.Fatal(err)
		}
		id[in.Symbol] = got.ID
	}
	const t0 = int64(1_766_500_200_000) // 2026-12-23T14:30:00Z, 9:30 in New York
	tfs := []marketdata.Timeframe{marketdata.TF30m, marketdata.TF1h, marketdata.TF12h, marketdata.TF1D}
	rows := make([]marketdata.Candle, 0, 3*len(tfs)+1)
	for _, sym := range []string{"AAPL", "SPY", "BTCUSDT"} {
		for _, tf := range tfs {
			rows = append(rows, marketdata.Candle{InstrumentID: id[sym], TF: tf, T: t0, O: 1, H: 1, L: 1, C: 1, V: 1})
		}
	}
	imported := marketdata.Candle{InstrumentID: id["AAPL"], TF: marketdata.TF1h, T: t0 + 3_600_000, O: 2, H: 2, L: 2, C: 2, V: 2, Imported: true}
	if err := s.UpsertCandles(ctx, append(rows, imported)); err != nil {
		t.Fatal(err)
	}
	covered := marketdata.Range{From: t0, To: t0 + 7_200_000}
	for _, sym := range []string{"AAPL", "BTCUSDT"} {
		if err := s.AddCoverage(ctx, marketdata.Series{InstrumentID: id[sym], TF: marketdata.TF1h}, covered); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	for _, sym := range []string{"AAPL", "SPY", "BTCUSDT"} {
		for _, tf := range tfs {
			got, err := s.Candles(ctx, marketdata.CandleRange{InstrumentID: id[sym], TF: tf, From: 0, To: t0 + 86_400_000, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			opens := make([]int64, 0, len(got))
			for _, c := range got {
				opens = append(opens, c.T)
			}
			want := []int64{t0}
			switch {
			case sym == "AAPL" && tf == marketdata.TF1h:
				want = []int64{imported.T}
			case sym != "BTCUSDT" && (tf == marketdata.TF1h || tf == marketdata.TF12h):
				want = nil
			}
			if !slices.Equal(opens, want) {
				t.Errorf("%s %v bars after the migration open at %v, want %v", sym, tf, opens, want)
			}
		}
	}
	for sym, want := range map[string]int{"AAPL": 0, "BTCUSDT": 1} {
		got, err := s.Coverage(ctx, marketdata.Series{InstrumentID: id[sym], TF: marketdata.TF1h}, covered)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != want {
			t.Errorf("%s 1h coverage after the migration = %v, want %d ranges", sym, got, want)
		}
	}
}
