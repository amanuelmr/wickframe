// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"math"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

type candlesInput struct {
	Instrument string `query:"instrument" required:"true" doc:"Instrument key, such as binance:BTCUSDT." example:"fake:DEMO"`
	TF         string `query:"tf" required:"true" enum:"1m,3m,5m,15m,30m,1h,2h,4h,6h,12h,1D,1W,1M" doc:"Timeframe."`
	From       int64  `query:"from" minimum:"0" doc:"Oldest open time to include, Unix ms."`
	To         int64  `query:"to" minimum:"0" doc:"Newest open time to include, Unix ms. Defaults to the newest bar."`
	Limit      int    `query:"limit" minimum:"1" maximum:"5000" default:"2000" doc:"Maximum number of bars."`
	Adjust     string `query:"adjust" enum:"raw,split,split_div" default:"raw" doc:"How bars are adjusted for corporate actions: raw as the source sent them, for splits, or for splits and dividends."`
}

type candlesOutput struct {
	Body candlePage
}

type candlePage struct {
	Bars            []bar  `json:"bars" doc:"Closed bars, oldest first: the newest ones in the range, up to limit."`
	NextTo          *int64 `json:"nextTo,omitempty" doc:"The to of the next older page, unless no older bars exist in the range. A page may be short, or empty, and still have one."`
	HistoryComplete bool   `json:"historyComplete" doc:"Whether the source keeps no bars, or has none, before the first one returned."`
	Gaps            []gap  `json:"gaps,omitempty" doc:"Ranges from the first bar on that should hold bars and do not, because the source lacks them for good, oldest first. A chart shows them as gaps, not joined across."`
	Adjusted        string `json:"adjusted,omitempty" doc:"For adjusted bars, names the corporate actions applied. Pages with different names were adjusted for different actions and must not be shown together."`
	AdjustedUntil   *int64 `json:"adjustedUntil,omitempty" doc:"For adjusted bars, the ex-date of the next corporate action, Unix ms: from a bar opening then on, every older bar reads adjusted differently and must be loaded again."`
}

type gap struct {
	From int64 `json:"from" doc:"Open time of the first missing bar, Unix ms."`
	To   int64 `json:"to" doc:"Open time after the last missing bar, Unix ms."`
}

type bar struct {
	T   int64   `json:"t" doc:"Open time, Unix ms."`
	O   float64 `json:"o"`
	H   float64 `json:"h"`
	L   float64 `json:"l"`
	C   float64 `json:"c"`
	V   float64 `json:"v"`
	Rev int16   `json:"rev" doc:"Revision; a correction has a higher one."`
}

// paged returns how many bars to leave out from the front of page, which
// may hold one more than limit, the to of the next older page, and whether
// there is none down to from.
func paged(page marketdata.Page, limit int, from int64) (int, *int64, bool) {
	switch {
	case len(page.Candles) > limit:
		next := page.Candles[1].T - 1
		return 1, &next, false
	case !page.Complete:
		next := page.Before - 1
		return 0, &next, false
	}
	return 0, nil, from == 0
}

func registerCandles(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "getCandles",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/candles",
		Summary:     "Candle history",
		Description: "Returns closed bars, paged backwards in time with nextTo. Bars the store lacks are fetched from the source and kept.",
		Tags:        []string{"Candles"},
		Errors:      []int{http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusBadGateway},
	}, func(ctx context.Context, in *candlesInput) (*candlesOutput, error) {
		instrument, err := instrumentByKey(ctx, s, in.Instrument)
		if err != nil {
			return nil, err
		}
		tf, _ := marketdata.ParseTimeframe(in.TF) // validated by the enum
		end := int64(math.MaxInt64)
		if in.To > 0 && in.To < end {
			end = in.To + 1
		}
		// One bar more than asked for tells whether older bars remain.
		adj, _ := marketdata.ParseAdjustment(in.Adjust) // validated by the enum
		page, err := s.History.Adjusted(ctx, instrument, tf, adj, marketdata.Range{From: in.From, To: end}, in.Limit+1)
		if source := (*marketdata.SourceError)(nil); errors.As(err, &source) {
			s.Log.WarnContext(ctx, "load history from the source", logx.KeyErr, err)
			return nil, huma.Error502BadGateway("source " + source.Source + " failed")
		}
		if err != nil {
			s.Log.ErrorContext(ctx, "read candles", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := &candlesOutput{}
		skip, next, complete := paged(page, in.Limit, in.From)
		out.Body.NextTo, out.Body.HistoryComplete, out.Body.Adjusted = next, complete, page.Adjusted
		if page.Until < math.MaxInt64 {
			out.Body.AdjustedUntil = &page.Until
		}
		cs := page.Candles[skip:]
		out.Body.Bars = make([]bar, len(cs))
		for i, c := range cs {
			out.Body.Bars[i] = bar{c.T, c.O, c.H, c.L, c.C, c.V, c.Rev}
		}
		for _, g := range page.Gaps {
			if len(cs) == 0 || g.To > cs[0].T {
				out.Body.Gaps = append(out.Body.Gaps, gap{g.From, g.To})
			}
		}
		return out, nil
	})
}
