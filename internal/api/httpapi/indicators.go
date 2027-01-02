// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"math"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

type catalogueOutput struct {
	Body catalogue
}

type catalogue struct {
	Indicators []descriptor `json:"indicators"`
}

type descriptor struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	ShortName string             `json:"shortName"`
	Category  indicator.Category `json:"category" enum:"moving_average,momentum,volatility,trend,volume,script"`
	Version   int                `json:"version" doc:"Bumped when the outputs' meaning changes; saved layouts record it."`
	Params    []param            `json:"params" doc:"In the order the settings form shows them."`
	Outputs   []output           `json:"outputs"`
	Pane      indicator.Pane     `json:"pane" enum:"overlay,separate" doc:"Drawn over the candles, or in a pane of its own."`
	Levels    []float64          `json:"levels" doc:"Default horizontal guides."`
	Range     *[2]float64        `json:"range,omitempty" doc:"The fixed range of the values, if they have one."`
	Reference reference          `json:"reference"`
	Disabled  string             `json:"disabled,omitempty" doc:"Why a script stopped, if it has; its values are then null."`
}

type param struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Schema map[string]any `json:"schema" doc:"JSON Schema of the value, with its default."`
}

type output struct {
	ID    string               `json:"id"`
	Kind  indicator.OutputKind `json:"kind" enum:"line,dots,histogram,volume"`
	Shift *shift               `json:"shift,omitempty" doc:"Drawn this many bars from the bar the value is computed at."`
}

type shift struct {
	Param string `json:"param"`
	Sign  int    `json:"sign" enum:"-1,1" doc:"Sign × (the param's value − 1) bars, later if positive."`
}

type reference struct {
	TALib string `json:"taLib,omitempty" doc:"The TA-Lib function the values are verified against."`
	Doc   string `json:"doc" doc:"The formula page, relative to the repository root."`
}

type seriesInput struct {
	ID         string `path:"id" doc:"Indicator id from the catalogue." example:"rsi"`
	Instrument string `query:"instrument" required:"true" doc:"Instrument key, such as binance:BTCUSDT." example:"fake:DEMO"`
	TF         string `query:"tf" required:"true" enum:"1m,3m,5m,15m,30m,1h,2h,4h,6h,12h,1D,1W,1M" doc:"Timeframe."`
	From       int64  `query:"from" minimum:"0" doc:"Oldest open time to include, Unix ms."`
	To         int64  `query:"to" minimum:"0" doc:"Newest open time to include, Unix ms. Defaults to the newest bar."`
	Limit      int    `query:"limit" minimum:"1" maximum:"5000" default:"2000" doc:"Maximum number of bars."`
	Params     string `query:"params" doc:"The params as a JSON object, such as {\"length\":14}; those left out take their defaults." example:"{\"length\":14}"`
	Adjust     string `query:"adjust" enum:"raw,split,split_div" default:"raw" doc:"How the bars it is computed on are adjusted for corporate actions, as for the candles."`
}

type seriesOutput struct {
	Body indicatorSeries
}

type indicatorSeries struct {
	Points          []point `json:"points" doc:"One per closed bar, oldest first: the newest ones in the range, up to limit."`
	NextTo          *int64  `json:"nextTo,omitempty" doc:"The to of the next older page, unless no older bars exist in the range. A page may be short, or empty, and still have one."`
	HistoryComplete bool    `json:"historyComplete" doc:"Whether the source keeps no bars, or has none, before the first one returned."`
	Adjusted        string  `json:"adjusted,omitempty" doc:"For adjusted bars, names the corporate actions applied, as for the candles."`
}

type point struct {
	T      int64        `json:"t" doc:"Open time of the bar, Unix ms."`
	Values outputValues `json:"values" doc:"Each output by id, null during warm-up or where it is not valid."`
}

// outputValues holds each output by id, nil where it is NaN.
type outputValues map[string]*float64

// Schema makes the values nullable, which a map's value schema is not.
func (outputValues) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: &huma.Schema{Type: huma.TypeNumber, Nullable: true}}
}

func registerIndicators(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "listIndicators",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/indicators",
		Summary:     "Indicator catalogue",
		Description: "Returns the indicators and what the UI needs to configure and draw them: the built-ins, then your scripts.",
		Tags:        []string{"Indicators"},
	}, func(ctx context.Context, _ *struct{}) (*catalogueOutput, error) {
		out := &catalogueOutput{}
		for _, d := range indicator.Builtins.Descriptors() {
			out.Body.Indicators = append(out.Body.Indicators, newDescriptor(d))
		}
		scs, err := s.Scripts.List(ctx, owner(ctx))
		if err != nil {
			return nil, scriptError(ctx, s, err)
		}
		for _, sc := range scs {
			d := newDescriptor(sc.Descriptor())
			d.Disabled = sc.Disabled
			out.Body.Indicators = append(out.Body.Indicators, d)
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "getIndicatorSeries",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/indicators/{id}/series",
		Summary:     "Indicator series",
		Description: "Returns an indicator's values for the closed bars of a range, paged like the candles. " +
			"The values match what live subscribers are sent.",
		Tags:   []string{"Indicators"},
		Errors: []int{http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusBadGateway},
	}, func(ctx context.Context, in *seriesInput) (*seriesOutput, error) {
		var params map[string]any
		if in.Params != "" {
			if err := json.Unmarshal([]byte(in.Params), &params); err != nil {
				return nil, huma.Error422UnprocessableEntity("invalid params", &huma.ErrorDetail{
					Location: "query.params", Message: "not a JSON object", Value: in.Params,
				})
			}
		}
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
		page, outs, d, err := s.Indicators.Series(ctx, instrument, tf, adj, in.ID, params, marketdata.Range{From: in.From, To: end}, in.Limit+1)
		if pe := (*indicator.ParamError)(nil); errors.As(err, &pe) {
			return nil, huma.Error422UnprocessableEntity("invalid param "+pe.Param, &huma.ErrorDetail{
				Location: "query.params." + pe.Param, Message: pe.Err.Error(), Value: params[pe.Param],
			})
		}
		if errors.Is(err, indicator.ErrUnknown) {
			return nil, huma.Error404NotFound("unknown indicator " + in.ID)
		}
		if source := (*marketdata.SourceError)(nil); errors.As(err, &source) {
			s.Log.WarnContext(ctx, "load history from the source", logx.KeyErr, err)
			return nil, huma.Error502BadGateway("source " + source.Source + " failed")
		}
		if err != nil {
			// A request the client gave up on, as a chart does when rebuilt, is not an error.
			if ctx.Err() == nil {
				s.Log.ErrorContext(ctx, "compute an indicator series", logx.KeyErr, err)
			}
			return nil, huma.Error500InternalServerError("")
		}
		out := &seriesOutput{}
		skip, next, complete := paged(page, in.Limit, in.From)
		out.Body.NextTo, out.Body.HistoryComplete, out.Body.Adjusted = next, complete, page.Adjusted
		bars, outs := page.Candles[skip:], outs[skip:]
		out.Body.Points = make([]point, len(bars))
		for i, b := range bars {
			values := make(outputValues, len(d.Outputs))
			for j, o := range d.Outputs {
				values[o.ID] = nil
				if v := outs[i][j]; !math.IsNaN(v) {
					values[o.ID] = &v
				}
			}
			out.Body.Points[i] = point{b.T, values}
		}
		return out, nil
	})
}

func newDescriptor(d indicator.Descriptor) descriptor {
	out := descriptor{
		ID: d.ID, Name: d.Name, ShortName: d.ShortName, Category: d.Category, Version: d.Version,
		Pane: d.Pane, Levels: d.Levels, Range: d.Range, Reference: reference{d.Reference.TALib, d.Reference.Doc}, Params: []param{},
	}
	if out.Levels == nil {
		out.Levels = []float64{}
	}
	for _, p := range d.Params {
		out.Params = append(out.Params, param{p.ID, p.Title, p.Schema()})
	}
	for _, o := range d.Outputs {
		out.Outputs = append(out.Outputs, output{ID: o.ID, Kind: o.Kind, Shift: (*shift)(o.Shift)})
	}
	return out
}
