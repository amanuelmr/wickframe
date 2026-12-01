// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func instrument(source, symbol, display string, kind marketdata.InstrumentKind) marketdata.Instrument {
	return marketdata.Instrument{
		Source: source, Symbol: symbol, Display: display, Kind: kind, Base: "B", Quote: "Q",
		TickSize: 0.01, LotSize: 0.001, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive,
	}
}

// TestInstruments runs the InstrumentRepository contract. newRepo must return
// an empty, migrated store each time it is called.
func TestInstruments(t *testing.T, newRepo func(t *testing.T) marketdata.InstrumentRepository) {
	btc := instrument("binance", "BTCUSDT", "BTC/USDT", marketdata.KindCryptoSpot)
	eth := instrument("binance", "ETHBTC", "ETH/BTC", marketdata.KindCryptoSpot)
	perp := instrument("binance", "BTCUSDT_PERP", "BTC/USDT perpetual", marketdata.KindCryptoPerp)
	xbt := instrument("kraken", "XBTUSD", "BTC/USD", marketdata.KindCryptoSpot)

	upsert := func(t *testing.T, repo marketdata.InstrumentRepository, ins ...marketdata.Instrument) {
		t.Helper()
		if err := repo.UpsertInstruments(t.Context(), ins); err != nil {
			t.Fatalf("UpsertInstruments: %v", err)
		}
	}
	keys := func(ins []marketdata.Instrument) []string {
		out := make([]string, len(ins))
		for i, in := range ins {
			out[i] = in.Key()
		}
		return out
	}

	t.Run("upsert keeps the ID and updates the rest", func(t *testing.T) {
		repo := newRepo(t)
		upsert(t, repo, btc, eth)
		first, err := repo.Instrument(t.Context(), "binance", "BTCUSDT")
		if err != nil || first.ID == 0 {
			t.Fatalf("Instrument = %+v, %v; want a stored instrument with an ID", first, err)
		}
		changed := btc
		changed.TickSize, changed.Status = 0.1, marketdata.StatusDelisted
		upsert(t, repo, changed)
		got, err := repo.Instrument(t.Context(), "binance", "BTCUSDT")
		if err != nil {
			t.Fatal(err)
		}
		changed.ID = first.ID
		if diff := cmp.Diff(changed, got); diff != "" {
			t.Errorf("instrument after the update (-want +got):\n%s", diff)
		}
	})

	t.Run("an unknown instrument is ErrNotFound", func(t *testing.T) {
		repo := newRepo(t)
		upsert(t, repo, btc)
		if _, err := repo.Instrument(t.Context(), "kraken", "BTCUSDT"); !errors.Is(err, marketdata.ErrNotFound) {
			t.Errorf("Instrument = %v, want ErrNotFound", err)
		}
	})

	t.Run("lists a source's instruments by symbol", func(t *testing.T) {
		repo := newRepo(t)
		upsert(t, repo, eth, xbt, perp, btc)
		got, err := repo.SourceInstruments(t.Context(), "binance")
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{"binance:BTCUSDT", "binance:BTCUSDT_PERP", "binance:ETHBTC"}, keys(got)); diff != "" {
			t.Errorf("keys (-want +got):\n%s", diff)
		}
	})

	t.Run("ranks the exact symbol first, then active, halted and delisted instruments", func(t *testing.T) {
		testSearchRanking(t, newRepo)
	})

	t.Run("searches by symbol or display prefix, filters and pages by key", func(t *testing.T) {
		repo := newRepo(t)
		upsert(t, repo, eth, xbt, perp, btc)
		for _, tt := range []struct {
			name string
			q    marketdata.InstrumentQuery
			want []string
		}{
			{"symbol prefix in any case", marketdata.InstrumentQuery{Text: "btcusdt"}, []string{"binance:BTCUSDT", "binance:BTCUSDT_PERP"}},
			{"display prefix", marketdata.InstrumentQuery{Text: "btc/"}, []string{"binance:BTCUSDT", "binance:BTCUSDT_PERP", "kraken:XBTUSD"}},
			{"not a prefix", marketdata.InstrumentQuery{Text: "USDT"}, []string{}},
			{"a percent sign is not a wildcard", marketdata.InstrumentQuery{Text: "%USD"}, []string{}},
			{"source", marketdata.InstrumentQuery{Source: "kraken"}, []string{"kraken:XBTUSD"}},
			{"kind", marketdata.InstrumentQuery{Kind: marketdata.KindCryptoPerp}, []string{"binance:BTCUSDT_PERP"}},
			{"first page", marketdata.InstrumentQuery{Limit: 2}, []string{"binance:BTCUSDT", "binance:BTCUSDT_PERP"}},
			{"next page", marketdata.InstrumentQuery{After: "binance:BTCUSDT_PERP", AfterRank: 1, Limit: 2}, []string{"binance:ETHBTC", "kraken:XBTUSD"}},
		} {
			q := tt.q
			if q.Limit == 0 {
				q.Limit = 10
			}
			got, err := repo.SearchInstruments(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, keys(got)); diff != "" {
				t.Errorf("%s (-want +got):\n%s", tt.name, diff)
			}
		}
	})
}

func testSearchRanking(t *testing.T, newRepo func(t *testing.T) marketdata.InstrumentRepository) {
	repo := newRepo(t)
	with := func(in marketdata.Instrument, status marketdata.InstrumentStatus) marketdata.Instrument {
		in.Status = status
		return in
	}
	if err := repo.UpsertInstruments(t.Context(), []marketdata.Instrument{
		with(instrument("binance", "ETHAEUR", "ETH/AEUR", marketdata.KindCryptoSpot), marketdata.StatusDelisted),
		with(instrument("binance", "ETHBTC", "ETH/BTC", marketdata.KindCryptoSpot), marketdata.StatusHalted),
		with(instrument("binance", "ETHUSDT", "ETH/USDT", marketdata.KindCryptoSpot), marketdata.StatusActive),
		with(instrument("kraken", "ETHUSD", "ETH/USD", marketdata.KindCryptoSpot), marketdata.StatusActive),
		with(instrument("kraken", "ETH", "ETH", marketdata.KindIndex), marketdata.StatusDelisted),
	}); err != nil {
		t.Fatal(err)
	}
	// Pages of two, each starting after the last result's rank and key.
	var pages [][]string
	q := marketdata.InstrumentQuery{Text: "eth", Limit: 2}
	for range 4 {
		got, err := repo.SearchInstruments(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			break
		}
		page := make([]string, len(got))
		for i, in := range got {
			page[i] = in.Key()
		}
		pages = append(pages, page)
		last := got[len(got)-1]
		q.After, q.AfterRank = last.Key(), q.Rank(last)
	}
	want := [][]string{
		{"kraken:ETH", "binance:ETHUSDT"},   // the exact symbol, then active
		{"kraken:ETHUSD", "binance:ETHBTC"}, // active, then halted
		{"binance:ETHAEUR"},                 // delisted
	}
	if diff := cmp.Diff(want, pages); diff != "" {
		t.Errorf("pages (-want +got):\n%s", diff)
	}
}

// TestCoverage runs the CoverageRepository contract. newRepo must return an
// empty, migrated store each time it is called.
func TestCoverage(t *testing.T, newRepo func(t *testing.T) marketdata.CoverageRepository) {
	series := marketdata.Series{InstrumentID: 42, TF: marketdata.TF1h}
	add := func(t *testing.T, repo marketdata.CoverageRepository, s marketdata.Series, rs ...marketdata.Range) {
		t.Helper()
		for _, r := range rs {
			if err := repo.AddCoverage(t.Context(), s, r); err != nil {
				t.Fatalf("AddCoverage(%+v): %v", r, err)
			}
		}
	}
	check := func(t *testing.T, repo marketdata.CoverageRepository, r marketdata.Range, want ...marketdata.Range) {
		t.Helper()
		got, err := repo.Coverage(t.Context(), series, r)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 && len(want) == 0 {
			return
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Coverage(%+v) (-want +got):\n%s", r, diff)
		}
	}

	t.Run("returns the ranges that overlap, oldest first", func(t *testing.T) {
		repo := newRepo(t)
		add(t, repo, series, marketdata.Range{From: 50, To: 60}, marketdata.Range{From: 10, To: 20}, marketdata.Range{From: 30, To: 40})
		check(t, repo, marketdata.Range{From: 15, To: 50}, marketdata.Range{From: 10, To: 20}, marketdata.Range{From: 30, To: 40})
		check(t, repo, marketdata.Range{From: 20, To: 30})
	})

	t.Run("merges ranges that overlap or touch", func(t *testing.T) {
		repo := newRepo(t)
		add(t, repo, series,
			marketdata.Range{From: 0, To: 10}, marketdata.Range{From: 20, To: 30}, marketdata.Range{From: 40, To: 50},
			marketdata.Range{From: 10, To: 25}, marketdata.Range{From: 5, To: 8},
		)
		check(t, repo, marketdata.Range{From: 0, To: 100}, marketdata.Range{From: 0, To: 30}, marketdata.Range{From: 40, To: 50})
	})

	t.Run("keeps series apart and ignores an empty range", func(t *testing.T) {
		repo := newRepo(t)
		add(t, repo, marketdata.Series{InstrumentID: 7, TF: marketdata.TF1h}, marketdata.Range{From: 0, To: 10})
		add(t, repo, marketdata.Series{InstrumentID: 42, TF: marketdata.TF1D}, marketdata.Range{From: 0, To: 10})
		add(t, repo, series, marketdata.Range{From: 5, To: 5})
		check(t, repo, marketdata.Range{From: 0, To: 100})
	})
}
