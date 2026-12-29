// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

type watchlistSection struct {
	Name  string   `json:"name" maxLength:"80" doc:"Empty for the first section, which holds the rows above the first header; the others are named, uniquely whatever their case."`
	Items []string `json:"items" maxItems:"500" doc:"Instrument keys, such as binance:BTCUSDT, in order, each once."`
}

type watchlist struct {
	ID        string             `json:"id" format:"uuid"`
	Name      string             `json:"name"`
	Sections  []watchlistSection `json:"sections" doc:"In order; the first is unnamed."`
	Access    string             `json:"access" enum:"owner,edit,read" doc:"What the caller may do: as its owner, edit it as shared with them, or only read it."`
	Version   int32              `json:"version" doc:"The stored version, also sent as the ETag."`
	CreatedAt time.Time          `json:"createdAt"`
	UpdatedAt time.Time          `json:"updatedAt"`
}

type watchlistSummary struct {
	ID        string    `json:"id" format:"uuid"`
	Name      string    `json:"name"`
	Items     int       `json:"items" doc:"How many instruments it holds."`
	Version   int32     `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type watchlistPage struct {
	Items         []watchlistSummary `json:"items" doc:"By name."`
	NextPageToken string             `json:"nextPageToken,omitempty" doc:"Absent on the last page."`
}

type watchlistInput struct {
	ID string `path:"id" format:"uuid"`
}

type createWatchlistInput struct {
	Body struct {
		ID       string             `json:"id" format:"uuid" doc:"Made by the client, so a retry cannot create it twice."`
		Name     string             `json:"name" minLength:"1" maxLength:"80" doc:"Unique per owner whatever its case."`
		Sections []watchlistSection `json:"sections,omitempty" doc:"Empty when left out."`
	}
}

type patchWatchlistInput struct {
	ID      string `path:"id" format:"uuid"`
	IfMatch string `header:"If-Match" doc:"The ETag of the version the change was made to; required."`
	Body    struct {
		Name *string `json:"name,omitempty" minLength:"1" maxLength:"80"`
	} `contentType:"application/merge-patch+json"`
}

type putWatchlistItemsInput struct {
	ID      string `path:"id" format:"uuid"`
	IfMatch string `header:"If-Match" doc:"The ETag of the version the change was made to; required."`
	Body    struct {
		Sections []watchlistSection `json:"sections" doc:"Replaces the watchlist's sections and rows as a whole."`
	}
}

type watchlistOutput struct {
	ETag string `header:"ETag"`
	Body watchlist
}

// watchlistConflict is a 412 Problem Details carrying the watchlist as stored.
type watchlistConflict struct {
	Problem
	Watchlist watchlist `json:"watchlist"`
}

func registerWatchlists(api huma.API, s Services) {
	conflict := map[string]*huma.Response{"412": {
		Description: "The change was made to a version no longer stored",
		Content: map[string]*huma.MediaType{"application/problem+json": {
			Schema: api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[watchlistConflict](), true, "WatchlistConflict"),
		}},
	}}
	huma.Register(api, huma.Operation{
		OperationID: "listWatchlists",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/watchlists",
		Summary:     "Watchlists",
		Description: "Returns the caller's watchlists by name. The first read gives an owner with none a watchlist of a few instruments of the first source.",
		Tags:        []string{"Watchlists"},
		Errors:      []int{http.StatusBadRequest},
	}, func(ctx context.Context, in *layoutsInput) (*struct{ Body watchlistPage }, error) {
		after := ""
		if in.PageToken != "" {
			b, err := base64.RawURLEncoding.DecodeString(in.PageToken)
			if err != nil {
				return nil, huma.Error400BadRequest("invalid page token")
			}
			after = string(b)
		}
		ws, err := s.Workspace.Watchlists(ctx, owner(ctx), after, in.PageSize+1, firstItems(s))
		if err != nil {
			s.Log.ErrorContext(ctx, "list watchlists", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		page := watchlistPage{Items: []watchlistSummary{}}
		if len(ws) > in.PageSize {
			ws = ws[:in.PageSize]
			page.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(workspace.NameKey(ws[len(ws)-1].Name)))
		}
		for _, w := range ws {
			page.Items = append(page.Items, watchlistSummary{
				ID: w.ID.String(), Name: w.Name, Items: w.Items, Version: w.Version,
				CreatedAt: time.UnixMilli(w.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(w.UpdatedAt).UTC(),
			})
		}
		return &struct{ Body watchlistPage }{page}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID:   "createWatchlist",
		Metadata:      allow(member),
		Method:        http.MethodPost,
		Path:          "/api/v1/watchlists",
		Summary:       "Create a watchlist",
		Tags:          []string{"Watchlists"},
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *createWatchlistInput) (*watchlistOutput, error) {
		wid, err := id.Parse(in.Body.ID)
		if err != nil {
			return nil, invalidField("body.id", "must be a UUID", in.Body.ID)
		}
		w, err := s.Workspace.CreateWatchlist(ctx, owner(ctx),
			workspace.Watchlist{ID: wid, Name: in.Body.Name, Sections: fromSections(in.Body.Sections)})
		if errors.Is(err, workspace.ErrVersionMismatch) {
			return nil, huma.Error409Conflict("a watchlist with this id exists")
		}
		return watchlistResponse(ctx, s, w, err, in.Body.Name)
	})
	huma.Register(api, huma.Operation{
		OperationID: "getWatchlist",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/watchlists/{id}",
		Summary:     "Watchlist",
		Tags:        []string{"Watchlists"},
		Errors:      []int{http.StatusNotFound},
	}, func(ctx context.Context, in *watchlistInput) (*watchlistOutput, error) {
		wid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no watchlist " + in.ID)
		}
		w, err := s.Workspace.Watchlist(ctx, owner(ctx), wid)
		return watchlistResponse(ctx, s, w, err, "")
	})
	change := func(ctx context.Context, rawID, ifMatch string, name *string, sections []workspace.Section) (*watchlistOutput, error) {
		wid, err := id.Parse(rawID)
		if err != nil {
			return nil, huma.Error404NotFound("no watchlist " + rawID)
		}
		expected, err := ifMatchVersion(ifMatch)
		if err != nil {
			return nil, err
		}
		w, err := s.Workspace.UpdateWatchlist(ctx, owner(ctx), wid, expected, name, sections)
		if errors.Is(err, workspace.ErrVersionMismatch) {
			stored, err := s.Workspace.Watchlist(ctx, owner(ctx), wid)
			if err == nil {
				p, _ := huma.NewError(http.StatusPreconditionFailed, "the watchlist changed elsewhere").(*Problem)
				return nil, &watchlistConflict{Problem: *p, Watchlist: toWatchlist(stored)}
			}
			return watchlistResponse(ctx, s, stored, err, "")
		}
		n := ""
		if name != nil {
			n = *name
		}
		return watchlistResponse(ctx, s, w, err, n)
	}
	precondition := "If-Match must name the stored version: without it the answer is 428, and for another version 412, whose body holds the watchlist as stored."
	huma.Register(api, huma.Operation{
		OperationID: "updateWatchlist",
		Metadata:    allow(member),
		Method:      http.MethodPatch,
		Path:        "/api/v1/watchlists/{id}",
		Summary:     "Rename a watchlist",
		Description: "Renames a watchlist, as a JSON Merge Patch. " + precondition,
		Tags:        []string{"Watchlists"},
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Responses:   conflict,
	}, func(ctx context.Context, in *patchWatchlistInput) (*watchlistOutput, error) {
		return change(ctx, in.ID, in.IfMatch, in.Body.Name, nil)
	})
	huma.Register(api, huma.Operation{
		OperationID: "setWatchlistItems",
		Metadata:    allow(member),
		Method:      http.MethodPut,
		Path:        "/api/v1/watchlists/{id}/items",
		Summary:     "Replace a watchlist's rows",
		Description: "Replaces a watchlist's sections and their instruments, in order. " + precondition,
		Tags:        []string{"Watchlists"},
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Responses:   conflict,
	}, func(ctx context.Context, in *putWatchlistItemsInput) (*watchlistOutput, error) {
		return change(ctx, in.ID, in.IfMatch, nil, fromSections(in.Body.Sections))
	})
	huma.Register(api, huma.Operation{
		OperationID:   "deleteWatchlist",
		Metadata:      allow(member),
		Method:        http.MethodDelete,
		Path:          "/api/v1/watchlists/{id}",
		Summary:       "Delete a watchlist",
		Description:   "Only its owner deletes a watchlist (403).",
		Tags:          []string{"Watchlists"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound},
	}, func(ctx context.Context, in *watchlistInput) (*struct{}, error) {
		wid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no watchlist " + in.ID)
		}
		err = s.Workspace.DeleteWatchlist(ctx, owner(ctx), wid)
		switch {
		case errors.Is(err, workspace.ErrNotFound):
			return nil, huma.Error404NotFound("no watchlist " + in.ID)
		case errors.Is(err, workspace.ErrForbidden):
			return nil, huma.Error403Forbidden("only its owner deletes a watchlist")
		case err != nil:
			s.Log.ErrorContext(ctx, "delete watchlist", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		return &struct{}{}, nil
	})
}

// ifMatchVersion reads the version an If-Match header names: 428 without one,
// and a version no layout or watchlist has when it does not parse.
func ifMatchVersion(h string) (int32, error) {
	if h == "" {
		return 0, huma.NewError(http.StatusPreconditionRequired, "If-Match must name the version the change was made to")
	}
	v, err := strconv.ParseInt(strings.Trim(strings.TrimPrefix(h, "W/"), `"`), 10, 32)
	if err != nil {
		v = -1
	}
	return int32(v), nil
}

// watchlistResponse answers with w, or with the problem err maps to.
func watchlistResponse(ctx context.Context, s Services, w workspace.Watchlist, err error, name string) (*watchlistOutput, error) {
	var invalid *workspace.ValidationError
	switch {
	case errors.As(err, &invalid):
		return nil, invalidField(invalid.Field, invalid.Message, nil)
	case errors.Is(err, workspace.ErrNotFound):
		return nil, huma.Error404NotFound("no such watchlist")
	case errors.Is(err, workspace.ErrForbidden):
		return nil, huma.Error403Forbidden("this watchlist is shared with you read-only")
	case errors.Is(err, workspace.ErrNameTaken):
		return nil, huma.Error409Conflict("a watchlist named "+strconv.Quote(strings.TrimSpace(name))+" exists",
			&huma.ErrorDetail{Location: "body.name", Message: "is used by another watchlist", Value: name})
	case err != nil:
		s.Log.ErrorContext(ctx, "watchlist", logx.KeyErr, err)
		return nil, huma.Error500InternalServerError("")
	}
	return &watchlistOutput{ETag: strconv.Quote(strconv.Itoa(int(w.Version))), Body: toWatchlist(w)}, nil
}

func toWatchlist(w workspace.Watchlist) watchlist {
	out := watchlist{
		ID: w.ID.String(), Name: w.Name, Sections: make([]watchlistSection, len(w.Sections)), Access: string(w.Access), Version: w.Version,
		CreatedAt: time.UnixMilli(w.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(w.UpdatedAt).UTC(),
	}
	for i, sec := range w.Sections {
		out.Sections[i] = watchlistSection(sec)
	}
	return out
}

func fromSections(in []watchlistSection) []workspace.Section {
	out := make([]workspace.Section, len(in))
	for i, sec := range in {
		out[i] = workspace.Section(sec)
	}
	return out
}

// firstItems picks what an owner's first watchlist holds: the demo market when
// the fake source is on, or else the first source's BTC and ETH in dollars,
// named as its connector names them even before its catalogue is in, or else
// its first instrument.
func firstItems(s Services) func(context.Context) []string {
	return func(ctx context.Context) []string {
		running := s.Sources.Running()
		if slices.Contains(running, "fake") {
			return []string{"fake:DEMO"}
		}
		connectors := map[string]string{}
		if all, err := s.Sources.Sources(ctx); err == nil {
			for _, src := range all {
				connectors[src.Slug] = src.Connector
			}
		}
		for _, slug := range running {
			if symbols, ok := wellKnown[connectors[slug]]; ok {
				return []string{slug + ":" + symbols[0], slug + ":" + symbols[1]}
			}
			ins, err := s.Instruments.SearchInstruments(ctx, marketdata.InstrumentQuery{Source: slug, Limit: 1})
			if err == nil && len(ins) > 0 {
				return []string{ins[0].Key()}
			}
		}
		return []string{"fake:DEMO"}
	}
}

// wellKnown are each connector's BTC and ETH in dollars, its most traded
// pairs: Binance's are against USDT, as its USD pairs barely trade.
var wellKnown = map[string][2]string{
	"binance":  {"BTCUSDT", "ETHUSDT"},
	"kraken":   {"BTC/USD", "ETH/USD"},
	"coinbase": {"BTC-USD", "ETH-USD"},
}
