// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

var stock = marketdata.Instrument{ID: 7, Source: "broker", Symbol: "ACME", Timezone: "America/New_York"}

// daily returns closed 1D bars of stock, labelled with their trading date at
// UTC midnight, all at price p with volume 100.
func daily(p float64, days ...string) []marketdata.Candle {
	out := make([]marketdata.Candle, len(days))
	for i, d := range days {
		day, _ := time.Parse(time.DateOnly, d)
		out[i] = marketdata.Candle{InstrumentID: stock.ID, TF: marketdata.TF1D, T: day.UnixMilli(), O: p, H: p, L: p, C: p, V: 100}
	}
	return out
}

func adjuster(t *testing.T, bars []marketdata.Candle, as ...marketdata.CorporateAction) *marketdata.Adjuster {
	t.Helper()
	m := newMemStore()
	if err := m.UpsertCandles(t.Context(), bars); err != nil {
		t.Fatal(err)
	}
	if err := m.ReplaceCorporateActions(t.Context(), stock.ID, as); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2024, 7, 1, 0, 0, 0, 0, time.UTC))
	return marketdata.NewAdjuster(m, m, marketdata.ConnectorMap{}, clk, slog.New(slog.DiscardHandler))
}

func closes(cs []marketdata.Candle) []float64 {
	out := make([]float64, len(cs))
	for i, c := range cs {
		out[i] = c.C
	}
	return out
}

var approx = cmpopts.EquateApprox(0, 1e-12)

func TestASplitDividesPricesAndMultipliesVolumeBeforeItsExDate_FRDATA12(t *testing.T) {
	bars := append(daily(1000, "2024-06-06", "2024-06-07"), daily(100, "2024-06-10", "2024-06-11")...)
	a := adjuster(t, bars, marketdata.CorporateAction{ExDate: "2024-06-10", Kind: marketdata.Split, Value: 10})
	got, err := a.Adjust(t.Context(), stock, marketdata.TF1D, marketdata.SplitAdjusted, bars)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]float64{100, 100, 100, 100}, closes(got.Candles), approx); diff != "" {
		t.Errorf("closes (-want +got):\n%s", diff)
	}
	if got.Candles[0].V != 1000 || got.Candles[2].V != 100 {
		t.Errorf("volumes %v and %v, want 1000 before the split and 100 after", got.Candles[0].V, got.Candles[2].V)
	}
	raw, _ := a.Adjust(t.Context(), stock, marketdata.TF1D, marketdata.Raw, bars)
	if diff := cmp.Diff([]float64{1000, 1000, 100, 100}, closes(raw.Candles)); diff != "" || bars[0].C != 1000 {
		t.Errorf("raw closes (-want +got):\n%s, and the bars read must not change", diff)
	}
	if raw.Token == got.Token {
		t.Errorf("raw and split-adjusted bars share the token %q", got.Token)
	}
}

func TestADividendScalesByTheCloseBeforeItWhateverPageIsRead_FRDATA12(t *testing.T) {
	bars := append(daily(50, "2024-03-01", "2024-03-04"), daily(49, "2024-03-05")...)
	a := adjuster(t, bars,
		marketdata.CorporateAction{ExDate: "2024-03-05", Kind: marketdata.Dividend, Value: 1},
		marketdata.CorporateAction{ExDate: "2024-03-05", Kind: marketdata.Split, Value: 2})
	split, _ := a.Adjust(t.Context(), stock, marketdata.TF1D, marketdata.SplitAdjusted, bars)
	all, err := a.Adjust(t.Context(), stock, marketdata.TF1D, marketdata.SplitDividends, bars)
	if err != nil {
		t.Fatal(err)
	}
	// 1 − 1/50 = 0.98 for the dividend, and half for the split.
	if diff := cmp.Diff([]float64{24.5, 24.5, 49}, closes(all.Candles), approx); diff != "" {
		t.Errorf("split and dividend adjusted closes (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]float64{25, 25, 49}, closes(split.Candles), approx); diff != "" {
		t.Errorf("split-adjusted closes, ignoring the dividend (-want +got):\n%s", diff)
	}
	older, _ := a.Adjust(t.Context(), stock, marketdata.TF1D, marketdata.SplitDividends, bars[:1])
	if diff := cmp.Diff(all.Candles[:1], older.Candles, approx); diff != "" || older.Token != all.Token {
		t.Errorf("an older page alone reads otherwise (-want +got):\n%s", diff)
	}
}

func TestAnExDateStartsAtMidnightWhereTheInstrumentTrades_FRDATA12(t *testing.T) {
	// 03:59 and 04:00 UTC are 23:59 on the 9th and midnight on the 10th in New York.
	bars := []marketdata.Candle{
		{InstrumentID: stock.ID, TF: marketdata.TF1m, T: time.Date(2024, 6, 10, 3, 59, 0, 0, time.UTC).UnixMilli(), O: 10, H: 10, L: 10, C: 10, V: 1},
		{InstrumentID: stock.ID, TF: marketdata.TF1m, T: time.Date(2024, 6, 10, 4, 0, 0, 0, time.UTC).UnixMilli(), O: 10, H: 10, L: 10, C: 10, V: 1},
	}
	a := adjuster(t, bars, marketdata.CorporateAction{ExDate: "2024-06-10", Kind: marketdata.Split, Value: 2})
	got, _ := a.Adjust(t.Context(), stock, marketdata.TF1m, marketdata.SplitAdjusted, bars)
	if diff := cmp.Diff([]float64{5, 10}, closes(got.Candles), approx); diff != "" {
		t.Errorf("closes (-want +got):\n%s", diff)
	}
}

func TestAnActionNotYetInEffectAdjustsNothingAndSaysWhenItWill_FRDATA12(t *testing.T) {
	bars := daily(100, "2024-06-27", "2024-06-28")
	a := adjuster(t, bars, marketdata.CorporateAction{ExDate: "2024-07-02", Kind: marketdata.Split, Value: 4})
	got, _ := a.Adjust(t.Context(), stock, marketdata.TF1D, marketdata.SplitAdjusted, bars)
	if diff := cmp.Diff([]float64{100, 100}, closes(got.Candles)); diff != "" {
		t.Errorf("closes (-want +got):\n%s", diff)
	}
	if want := time.Date(2024, 7, 2, 0, 0, 0, 0, time.UTC).UnixMilli(); got.Until != want {
		t.Errorf("until %d, want %d, the ex-date's daily bar", got.Until, want)
	}
	none, _ := a.Adjust(t.Context(), stock, marketdata.TF1D, marketdata.Raw, bars)
	if none.Until != math.MaxInt64 {
		t.Errorf("raw bars are until %d, want never", none.Until)
	}
}

// actionSource is a connector that provides corporate actions.
type actionSource struct {
	marketdata.Connector
	actions []marketdata.CorporateAction
	calls   int
}

func (s *actionSource) CorporateActions(context.Context, string) ([]marketdata.CorporateAction, error) {
	s.calls++
	return s.actions, nil
}

func TestActionsAreFetchedFromASourceThatHasThemTwiceADay_FRDATA12(t *testing.T) {
	m := newMemStore()
	src := &actionSource{actions: []marketdata.CorporateAction{
		{ExDate: "2024-06-10", Kind: marketdata.Dividend, Value: 0.25},
		{ExDate: "2024-06-10", Kind: marketdata.Dividend, Value: 0.75}, // a special one paid with it
	}}
	clk := clock.NewFake(time.Date(2024, 7, 1, 0, 0, 0, 0, time.UTC))
	a := marketdata.NewAdjuster(m, m, marketdata.ConnectorMap{"broker": src}, clk, slog.New(slog.DiscardHandler))
	if _, err := a.Actions(t.Context(), stock); err != nil {
		t.Fatal(err)
	}
	want := []marketdata.CorporateAction{{ExDate: "2024-06-10", Kind: marketdata.Dividend, Value: 1}}
	if diff := cmp.Diff(want, m.actions[stock.ID]); diff != "" || a.Version() != 1 {
		t.Errorf("stored (-want +got):\n%s, version %d, want 1", diff, a.Version())
	}
	clk.Advance(11 * time.Hour)
	_, _ = a.Actions(t.Context(), stock)
	clk.Advance(time.Hour)
	_, _ = a.Actions(t.Context(), stock)
	if src.calls != 2 || a.Version() != 1 {
		t.Errorf("%d fetches in 12 h and version %d, want 2, and no change as the actions are the same", src.calls, a.Version())
	}
}
