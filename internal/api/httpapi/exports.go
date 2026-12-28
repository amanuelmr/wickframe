// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/api/httpapi/export"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

type exportInput struct {
	Instrument string `query:"instrument" required:"true" doc:"Instrument key, such as binance:BTCUSDT." example:"fake:DEMO"`
	TF         string `query:"tf" required:"true" enum:"1m,3m,5m,15m,30m,1h,2h,4h,6h,12h,1D,1W,1M" doc:"Timeframe."`
	From       int64  `query:"from" minimum:"0" doc:"Oldest open time to include, Unix ms; by default the oldest bar stored."`
	To         int64  `query:"to" minimum:"0" doc:"Newest open time to include, Unix ms; by default the newest bar stored."`
	Format     string `query:"format" enum:"csv,parquet" default:"csv" doc:"csv, the Wickframe CSV that imports back, or parquet."`
}

// exportPage is how many bars an export reads at a time.
const exportPage = 10_000

var contentTypes = map[export.Format]string{export.CSV: "text/csv; charset=utf-8", export.Parquet: "application/vnd.apache.parquet"}

// unsafeName matches what a file name leaves out of a symbol.
var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func registerExports(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "exportCandles",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/candles:export",
		Summary:     "Export stored candles",
		Description: "Streams the stored closed bars of a range, oldest first, as a file: the Wickframe CSV, which imports back as it is, or Parquet. " +
			"Only bars already stored are exported, and a range of more than server.maxExportBars bars is refused.",
		Tags:   []string{"Candles"},
		Errors: []int{http.StatusNotFound, http.StatusUnprocessableEntity},
		Responses: map[string]*huma.Response{"200": {
			Description: "The file.",
			Content:     map[string]*huma.MediaType{"text/csv": {}, "application/vnd.apache.parquet": {}},
		}},
	}, func(ctx context.Context, in *exportInput) (*huma.StreamResponse, error) {
		instrument, err := instrumentByKey(ctx, s, in.Instrument)
		if err != nil {
			return nil, err
		}
		tf, _ := marketdata.ParseTimeframe(in.TF) // validated by the enum
		r := marketdata.CandleRange{InstrumentID: instrument.ID, TF: tf, From: in.From, To: math.MaxInt64, Limit: exportPage}
		if in.To > 0 && in.To < math.MaxInt64 {
			r.To = in.To + 1
		}
		n, err := s.Exports.CountCandles(ctx, r)
		if err != nil {
			s.Log.ErrorContext(ctx, "count candles to export", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		if n > s.MaxExportBars {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("the range holds %d bars, more than the %d an export may; export a shorter one", n, s.MaxExportBars))
		}
		format := export.Format(in.Format)
		name := fmt.Sprintf("%s-%s.%s", unsafeName.ReplaceAllString(instrument.Symbol, "_"), tf, format)
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			hc.SetHeader("Content-Type", contentTypes[format])
			hc.SetHeader("Content-Disposition", `attachment; filename="`+name+`"`)
			next := func() ([]marketdata.Candle, error) {
				cs, err := s.Exports.CandlesFrom(ctx, r)
				if len(cs) > 0 {
					r.From = cs[len(cs)-1].T + 1
				}
				return cs, err //nolint:wrapcheck // logged below
			}
			if err := export.Write(hc.BodyWriter(), format, next); err != nil {
				s.Log.ErrorContext(ctx, "export candles", logx.KeyErr, err)
				// Ends the response unfinished, so the client sees the file is cut short.
				panic(http.ErrAbortHandler)
			}
		}}, nil
	})
}
