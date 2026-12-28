// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// ExportRepository stores candles and reads them for export.
type ExportRepository interface {
	marketdata.CandleRepository
	marketdata.CandleExportRepository
}

// TestCandleExports runs the CandleExportRepository contract.
func TestCandleExports(t *testing.T, newRepo func(t *testing.T) ExportRepository) {
	const hour = int64(3_600_000)
	repo := newRepo(t)
	other := Bar(1)
	other.TF = marketdata.TF1D
	if err := repo.UpsertCandles(t.Context(), []marketdata.Candle{Bar(3), Bar(0), Bar(2), Bar(1), Bar(4), other}); err != nil {
		t.Fatal(err)
	}
	r := marketdata.CandleRange{InstrumentID: 42, TF: marketdata.TF1h, From: T0 + hour, To: T0 + 4*hour, Limit: 2}

	got, err := repo.CandlesFrom(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]marketdata.Candle{Bar(1), Bar(2)}, got); diff != "" {
		t.Errorf("CandlesFrom keeps the oldest at the limit, oldest first (-want +got):\n%s", diff)
	}
	n, err := repo.CountCandles(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("CountCandles of [1h, 4h) = %d, want 3, whatever the limit", n)
	}
}
