// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

type anchor struct {
	T int64   `json:"t" doc:"Time, Unix ms UTC; never a bar index."`
	P float64 `json:"p" doc:"Price."`
}

type drawingStyle struct {
	Color  string    `json:"color" enum:"ink,series-1,series-2,series-3,series-4,series-5,series-6" doc:"The chart's ink or one of its series colours, by token, so the drawing follows the theme."`
	Width  int       `json:"width" minimum:"1" maximum:"4" doc:"Line width in CSS pixels."`
	Dash   bool      `json:"dash"`
	Levels []float64 `json:"levels,omitempty" doc:"A Fibonacci retracement's levels, as fractions of its height."`
}

type drawing struct {
	ID        string       `json:"id" format:"uuid"`
	Tool      string       `json:"tool" enum:"trend_line,ray,horizontal_line,vertical_line,rectangle,fib_retracement,text,parallel_channel,fib_extension,position,price_range,date_range"`
	Anchors   []anchor     `json:"anchors" minItems:"1" maxItems:"3" doc:"Three for a parallel channel, Fibonacci extension or position (entry, target, stop); one for a horizontal or vertical line or text; two otherwise."`
	Style     drawingStyle `json:"style"`
	Text      string       `json:"text,omitempty" maxLength:"500" doc:"A text label's text, shown as plain text."`
	V         int32        `json:"v" doc:"Version of the anchors and style schema."`
	Z         int32        `json:"z" doc:"Stacking order; higher is drawn on top."`
	Locked    bool         `json:"locked"`
	Hidden    bool         `json:"hidden"`
	Version   int32        `json:"version" minimum:"0" doc:"The stored version. In a change, the version it was made to, or 0 for a new drawing."`
	UpdatedAt int64        `json:"updatedAt,omitempty" readOnly:"true" doc:"Unix ms UTC."`
}

type deletion struct {
	ID      string `json:"id" format:"uuid"`
	Version int32  `json:"version" minimum:"1"`
}

type drawingList struct {
	Items []drawing `json:"items" doc:"The drawings on the instrument, by z."`
}

type drawingsInput struct {
	Layout     string `query:"layout" required:"true" format:"uuid" doc:"The layout the drawings are in."`
	Instrument string `query:"instrument" required:"true" doc:"Instrument key, such as binance:BTCUSDT."`
}

type batchInput struct {
	Body struct {
		Layout     string     `json:"layout" format:"uuid" doc:"The layout of every drawing changed."`
		Instrument string     `json:"instrument" doc:"Instrument key of every drawing changed."`
		Upserts    []drawing  `json:"upserts,omitempty" maxItems:"500"`
		Deletes    []deletion `json:"deletes,omitempty" maxItems:"500"`
	}
}

// drawingConflict is a 409 Problem Details carrying the drawings as stored,
// so the client can reconcile without reading them again.
type drawingConflict struct {
	Problem
	Items []drawing `json:"items"`
}

func registerDrawings(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "listDrawings",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/drawings",
		Summary:     "Drawings",
		Description: "Returns the drawings on an instrument of a layout the caller owns or that is shared with them, also for a source no longer configured.",
		Tags:        []string{"Drawings"},
		Errors:      []int{http.StatusNotFound},
	}, func(ctx context.Context, in *drawingsInput) (*struct{ Body drawingList }, error) {
		lid, err := id.Parse(in.Layout)
		if err != nil {
			return nil, invalidField("query.layout", "must be a UUID", in.Layout)
		}
		ds, err := s.Workspace.Drawings(ctx, owner(ctx), lid, in.Instrument)
		if errors.Is(err, workspace.ErrNotFound) {
			return nil, huma.Error404NotFound("no layout " + in.Layout)
		}
		if err != nil {
			s.Log.ErrorContext(ctx, "list drawings", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		return &struct{ Body drawingList }{drawingList{Items: toDrawings(ds)}}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "batchUpdateDrawings",
		Metadata:    allow(member),
		Method:      http.MethodPost,
		Path:        "/api/v1/drawings:batchUpdate",
		Summary:     "Change drawings",
		Description: "Creates, updates and deletes the drawings of a layout on one instrument, all or none, and returns its drawings there. " +
			"A change made to a version no longer stored fails the batch with 409, whose body holds the drawings as stored.",
		Tags:   []string{"Drawings"},
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity},
		Responses: map[string]*huma.Response{"409": {
			Description: "A change was made to a version no longer stored",
			Content: map[string]*huma.MediaType{"application/problem+json": {
				Schema: api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[drawingConflict](), true, "DrawingConflict"),
			}},
		}},
	}, func(ctx context.Context, in *batchInput) (*struct{ Body drawingList }, error) {
		lid, err := id.Parse(in.Body.Layout)
		if err != nil {
			return nil, invalidField("body.layout", "must be a UUID", in.Body.Layout)
		}
		changes := make([]workspace.Change, 0, len(in.Body.Upserts)+len(in.Body.Deletes))
		for i, d := range in.Body.Upserts {
			did, err := id.Parse(d.ID)
			if err != nil {
				return nil, invalidID("body.upserts", i, d.ID)
			}
			changes = append(changes, workspace.Change{Drawing: fromDrawing(did, d), Version: d.Version})
		}
		for i, d := range in.Body.Deletes {
			did, err := id.Parse(d.ID)
			if err != nil {
				return nil, invalidID("body.deletes", i, d.ID)
			}
			changes = append(changes, workspace.Change{Drawing: workspace.Drawing{ID: did}, Delete: true, Version: d.Version})
		}
		ds, layoutOwner, err := s.Workspace.Apply(ctx, owner(ctx), lid, in.Body.Instrument, changes)
		var invalid *workspace.ValidationError
		switch {
		case errors.As(err, &invalid):
			return nil, huma.Error422UnprocessableEntity(invalid.Message, &huma.ErrorDetail{Location: invalid.Field, Message: invalid.Message})
		case errors.Is(err, workspace.ErrNotFound):
			return nil, huma.Error404NotFound("no layout " + in.Body.Layout)
		case errors.Is(err, workspace.ErrForbidden):
			return nil, huma.Error403Forbidden("this layout is shared with you read-only")
		case errors.Is(err, workspace.ErrVersionMismatch):
			current, err := s.Workspace.Drawings(ctx, owner(ctx), lid, in.Body.Instrument)
			if err != nil {
				s.Log.ErrorContext(ctx, "list drawings", logx.KeyErr, err)
				return nil, huma.Error500InternalServerError("")
			}
			p, _ := huma.NewError(http.StatusConflict, "a drawing changed or was deleted elsewhere").(*Problem)
			return nil, &drawingConflict{Problem: *p, Items: toDrawings(current)}
		case err != nil:
			s.Log.ErrorContext(ctx, "change drawings", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		shapes := make(map[id.ID]*alert.Shape, len(changes))
		for _, c := range changes {
			shapes[c.Drawing.ID] = nil
			if !c.Delete {
				sh := shape(c.Drawing)
				shapes[c.Drawing.ID] = &sh
			}
		}
		if err := s.Alerts.Redraw(ctx, layoutOwner, lid, shapes); err != nil {
			s.Log.ErrorContext(ctx, "follow drawings with their alerts", logx.KeyErr, err)
			s.Reconciler.Owner(layoutOwner)
		}
		return &struct{ Body drawingList }{drawingList{Items: toDrawings(ds)}}, nil
	})
}

func invalidID(at string, i int, v string) error {
	return huma.Error422UnprocessableEntity("invalid drawing id", &huma.ErrorDetail{
		Location: at + "[" + strconv.Itoa(i) + "].id", Message: "must be a UUID", Value: v,
	})
}

func toDrawings(ds []workspace.Drawing) []drawing {
	out := make([]drawing, len(ds))
	for i, d := range ds {
		as := make([]anchor, len(d.Anchors))
		for j, a := range d.Anchors {
			as[j] = anchor(a)
		}
		out[i] = drawing{
			ID: d.ID.String(), Tool: string(d.Tool), Anchors: as, Style: drawingStyle(d.Style), Text: d.Text,
			V: d.V, Z: d.Z, Locked: d.Locked, Hidden: d.Hidden, Version: d.Version, UpdatedAt: d.UpdatedAt,
		}
	}
	return out
}

func fromDrawing(did id.ID, d drawing) workspace.Drawing {
	as := make([]workspace.Anchor, len(d.Anchors))
	for j, a := range d.Anchors {
		as[j] = workspace.Anchor(a)
	}
	return workspace.Drawing{
		ID: did, Tool: workspace.Tool(d.Tool), Anchors: as, Style: workspace.Style(d.Style), Text: d.Text,
		V: d.V, Z: d.Z, Locked: d.Locked, Hidden: d.Hidden,
	}
}
