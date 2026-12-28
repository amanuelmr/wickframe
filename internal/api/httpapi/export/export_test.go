// SPDX-License-Identifier: AGPL-3.0-only

package export_test

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/parquet-go/parquet-go"

	"github.com/amanuelmr/wickframe/internal/api/httpapi/export"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/csvimport"
)

// bars returns awkward bars: prices that print long, tiny and huge ones, and
// bars with and without quote volume and trades.
func bars() []marketdata.Candle {
	qv, n := 1234.5678, int32(42)
	return []marketdata.Candle{
		{T: 1_767_225_600_000, O: 0.1 + 0.2, H: 65_432.10987654321, L: 1e-8, C: 0.3, V: 0, QV: &qv, N: &n},
		{T: 1_767_225_660_000, O: 1, H: math.MaxFloat64 / 2, L: 0.5, C: 1, V: 123456789.25},
	}
}

// pages hands out cs in pages of one, then none.
func pages(cs []marketdata.Candle) func() ([]marketdata.Candle, error) {
	return func() ([]marketdata.Candle, error) {
		if len(cs) == 0 {
			return nil, nil
		}
		page := cs[:1]
		cs = cs[1:]
		return page, nil
	}
}

func TestACSVExportReadsBackAsTheWickframeCSV_FRDATA15(t *testing.T) {
	var b bytes.Buffer
	if err := export.Write(&b, export.CSV, pages(bars())); err != nil {
		t.Fatal(err)
	}
	r, err := csvimport.Open(bytes.NewReader(b.Bytes()), int64(b.Len()), csvimport.Wickframe)
	if err != nil {
		t.Fatal(err)
	}
	var got []marketdata.Candle
	for {
		row, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("%v in\n%s", err, b.String())
		}
		got = append(got, marketdata.Candle{T: row.T, O: row.O, H: row.H, L: row.L, C: row.C, V: row.V, QV: row.QV, N: row.N})
	}
	if diff := cmp.Diff(bars(), got); diff != "" {
		t.Errorf("read back (-want +got):\n%s", diff)
	}
}

func TestAParquetExportHoldsEveryBar_FRDATA15(t *testing.T) {
	var b bytes.Buffer
	if err := export.Write(&b, export.Parquet, pages(bars())); err != nil {
		t.Fatal(err)
	}
	rows, err := parquet.Read[export.Row](bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]marketdata.Candle, 0, len(rows))
	for _, r := range rows {
		got = append(got, marketdata.Candle{T: r.Time, O: r.Open, H: r.High, L: r.Low, C: r.Close, V: r.Volume, QV: r.QuoteVolume, N: r.Trades})
	}
	if diff := cmp.Diff(bars(), got); diff != "" {
		t.Errorf("read back (-want +got):\n%s", diff)
	}
}
