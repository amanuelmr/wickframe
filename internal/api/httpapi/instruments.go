// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

type instrument struct {
	Key      string  `json:"key" doc:"Source slug and symbol, such as binance:BTCUSDT."`
	Source   string  `json:"source"`
	Symbol   string  `json:"symbol" doc:"The source's own symbol."`
	Display  string  `json:"display" doc:"Display name, such as BTC/USDT."`
	Kind     string  `json:"kind" enum:"crypto_spot,crypto_perp,equity,etf,fx,index"`
	Base     string  `json:"base"`
	Quote    string  `json:"quote"`
	TickSize float64 `json:"tickSize" doc:"Minimum price increment."`
	LotSize  float64 `json:"lotSize" doc:"Minimum quantity increment."`
	Session  string  `json:"session" doc:"24x7 or a session spec reference."`
	Timezone string  `json:"timezone" doc:"IANA time zone name."`
	Status   string  `json:"status" enum:"active,halted,delisted"`
}

func newInstrument(in marketdata.Instrument) instrument {
	return instrument{
		Key: in.Key(), Source: in.Source, Symbol: in.Symbol, Display: in.Display, Kind: string(in.Kind),
		Base: in.Base, Quote: in.Quote, TickSize: in.TickSize, LotSize: in.LotSize,
		Session: in.Session, Timezone: in.Timezone, Status: string(in.Status),
	}
}

type searchInstrumentsInput struct {
	Query     string `query:"query" doc:"Case-insensitive prefix of the symbol or display name."`
	Source    string `query:"source" doc:"Source slug, such as binance."`
	Kind      string `query:"kind" enum:"crypto_spot,crypto_perp,equity,etf,fx,index"`
	PageSize  int    `query:"pageSize" minimum:"1" maximum:"500" default:"50"`
	PageToken string `query:"pageToken" doc:"The nextPageToken of the previous page."`
}

type instrumentPage struct {
	Items         []instrument `json:"items" doc:"The exact symbol match first, then active, halted and delisted instruments, each by key."`
	NextPageToken string       `json:"nextPageToken,omitempty" doc:"Absent on the last page."`
}

// parsePageToken reads a token of the last result's rank and key.
func parsePageToken(token string) (rank int, key string, ok bool) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, "", false
	}
	r, key, ok := strings.Cut(string(b), ":")
	rank, err = strconv.Atoi(r)
	return rank, key, ok && err == nil
}

type instrumentInput struct {
	Key string `path:"key" doc:"Instrument key, such as binance:BTCUSDT." example:"fake:DEMO"`
}

func registerInstruments(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "searchInstruments",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/instruments",
		Summary:     "Search instruments",
		Description: "Searches the local instrument catalogue; it never calls the source.",
		Tags:        []string{"Instruments"},
		Errors:      []int{http.StatusBadRequest, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *searchInstrumentsInput) (*struct{ Body instrumentPage }, error) {
		q := marketdata.InstrumentQuery{Text: in.Query, Source: in.Source, Kind: marketdata.InstrumentKind(in.Kind), Limit: in.PageSize + 1}
		if in.PageToken != "" {
			var ok bool
			if q.AfterRank, q.After, ok = parsePageToken(in.PageToken); !ok {
				return nil, huma.Error400BadRequest("invalid page token")
			}
		}
		// One more than a page tells whether another page follows.
		found, err := s.Instruments.SearchInstruments(ctx, q)
		if err != nil {
			s.Log.ErrorContext(ctx, "search instruments", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := &struct{ Body instrumentPage }{}
		if len(found) > in.PageSize {
			found = found[:in.PageSize]
			last := found[len(found)-1]
			out.Body.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(q.Rank(last)) + ":" + last.Key()))
		}
		out.Body.Items = make([]instrument, len(found))
		for i, f := range found {
			out.Body.Items[i] = newInstrument(f)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getInstrument",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/instruments/{key}",
		Summary:     "Get an instrument",
		Tags:        []string{"Instruments"},
		Errors:      []int{http.StatusNotFound},
	}, func(ctx context.Context, in *instrumentInput) (*struct{ Body instrument }, error) {
		found, err := instrumentByKey(ctx, s, in.Key)
		if err != nil {
			return nil, err
		}
		return &struct{ Body instrument }{newInstrument(found)}, nil
	})
}
