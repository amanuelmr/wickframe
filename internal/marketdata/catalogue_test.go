// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// stubConnector serves fixed instruments and history from functions.
type stubConnector struct {
	instruments []marketdata.Instrument
	err         error
	history     func(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error)
}

func (s *stubConnector) Info() marketdata.ConnectorInfo { return marketdata.ConnectorInfo{ID: "stub"} }

func (s *stubConnector) Instruments(context.Context) ([]marketdata.Instrument, error) {
	return slices.Clone(s.instruments), s.err
}

func (s *stubConnector) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	return s.history(ctx, req)
}

func (s *stubConnector) Stream(context.Context, []marketdata.StreamSub, <-chan []marketdata.StreamSub, marketdata.StreamSink) error {
	return nil
}

func listed(symbol string, tick float64, status marketdata.InstrumentStatus) marketdata.Instrument {
	return marketdata.Instrument{
		Symbol: symbol, Display: symbol, Kind: marketdata.KindCryptoSpot, Base: "B", Quote: "Q",
		TickSize: tick, LotSize: 1, Session: "24x7", Timezone: "UTC", Status: status,
	}
}

func TestSyncCatalogueRecordsWhatChanged(t *testing.T) {
	store := newMemStore()
	c := &stubConnector{instruments: []marketdata.Instrument{
		listed("AAA", 0.01, marketdata.StatusActive), listed("BBB", 0.01, marketdata.StatusActive),
		listed("CCC", 0.01, marketdata.StatusActive), listed("DDD", 0.01, marketdata.StatusActive),
		listed("FFF", 0.01, marketdata.StatusActive),
	}}
	diff, err := marketdata.SyncCatalogue(t.Context(), store, "src", c)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(marketdata.CatalogueDiff{New: []string{"AAA", "BBB", "CCC", "DDD", "FFF"}}, diff); diff != "" {
		t.Errorf("first sync (-want +got):\n%s", diff)
	}
	before, _ := store.SourceInstruments(t.Context(), "src")

	c.instruments = []marketdata.Instrument{
		listed("AAA", 0.01, marketdata.StatusActive),   // unchanged
		listed("BBB", 0.001, marketdata.StatusActive),  // precision changed
		listed("CCC", 0.01, marketdata.StatusDelisted), // delisted by the source
		listed("EEE", 0.01, marketdata.StatusActive),   // new; DDD and FFF are gone
	}
	diff, err = marketdata.SyncCatalogue(t.Context(), store, "src", c)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(marketdata.CatalogueDiff{New: []string{"EEE"}, Delisted: []string{"CCC", "DDD", "FFF"}, Changed: []string{"BBB"}}, diff); diff != "" {
		t.Errorf("second sync (-want +got):\n%s", diff)
	}
	for _, in := range before {
		if now, _ := store.Instrument(t.Context(), "src", in.Symbol); now.ID != in.ID {
			t.Errorf("%s changed ID from %d to %d", in.Symbol, in.ID, now.ID)
		}
	}
	if d, _ := store.Instrument(t.Context(), "src", "DDD"); d.Status != marketdata.StatusDelisted {
		t.Errorf("DDD, no longer listed, has status %q, want delisted", d.Status)
	}
	if b, _ := store.Instrument(t.Context(), "src", "BBB"); b.TickSize != 0.001 || b.Source != "src" {
		t.Errorf("BBB = %+v, want tick size 0.001 under source src", b)
	}
}

func TestSyncCatalogueStoresNothingWhenTheSourceFails(t *testing.T) {
	store := newMemStore()
	c := &stubConnector{instruments: []marketdata.Instrument{listed("AAA", 0.01, marketdata.StatusActive)}, err: errors.New("HTTP 503")}
	if _, err := marketdata.SyncCatalogue(t.Context(), store, "src", c); err == nil {
		t.Fatal("SyncCatalogue succeeded with a failing source")
	}
	if got, _ := store.SourceInstruments(t.Context(), "src"); len(got) != 0 {
		t.Errorf("stored %d instruments, want none", len(got))
	}
}

func TestStreamSubsSkipsInstrumentsThatDoNotTrade(t *testing.T) {
	got := marketdata.StreamSubs([]marketdata.Instrument{
		listed("AAA", 1, marketdata.StatusActive), listed("BBB", 1, marketdata.StatusHalted),
		listed("CCC", 1, marketdata.StatusDelisted), listed("DDD", 1, marketdata.StatusActive),
	}, marketdata.TF1m)
	want := []marketdata.StreamSub{{Symbol: "AAA", TF: marketdata.TF1m}, {Symbol: "DDD", TF: marketdata.TF1m}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("subs (-want +got):\n%s", diff)
	}
}
