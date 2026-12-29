// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

type indicatorInstance struct {
	ID     string         `json:"id" minLength:"1" doc:"Indicator id, as in GET /indicators."`
	Params map[string]any `json:"params" doc:"Parameter values; defaults where left out."`
	Scale  string         `json:"scale,omitempty" enum:"linear,log,percent" doc:"The scale of the indicator's own pane; linear when absent."`
}

type timeRange struct {
	From int64 `json:"from" doc:"Unix ms UTC."`
	To   int64 `json:"to" doc:"Unix ms UTC."`
}

type pane struct {
	Instrument string              `json:"instrument" pattern:"^[^:]+:.+$" doc:"Instrument key, such as binance:BTCUSDT."`
	TF         string              `json:"tf" enum:"1m,3m,5m,15m,30m,1h,2h,4h,6h,12h,1D,1W,1M"`
	Type       string              `json:"type" enum:"candles,bars,line,area" doc:"Chart type."`
	Volume     bool                `json:"volume"`
	Scale      string              `json:"scale,omitempty" enum:"linear,log,percent" doc:"The price pane's scale; linear when absent."`
	Adjust     string              `json:"adjust,omitempty" enum:"raw,split,split_div" doc:"How prices and indicators are adjusted for corporate actions; raw when absent."`
	Indicators []indicatorInstance `json:"indicators" maxItems:"10" doc:"In the order they were added, which sets their colours."`
	Range      *timeRange          `json:"range,omitempty" doc:"The visible time range; the newest bars when absent."`
}

type layoutDoc struct {
	Panes []pane    `json:"panes" minItems:"1" maxItems:"4" doc:"The layout's charts, as many as its grid holds, left to right and top to bottom."`
	Grid  string    `json:"grid,omitempty" enum:"1,2,3,4,2x2" doc:"How the charts are arranged: 1 to 4 side by side, or 2x2; 1 when absent."`
	Sync  *gridSync `json:"sync,omitempty" doc:"What the grid's charts share; nothing when absent."`
}

type gridSync struct {
	Crosshair bool `json:"crosshair,omitempty" doc:"The crosshair's time."`
	Range     bool `json:"range,omitempty" doc:"The visible time range."`
	Symbol    bool `json:"symbol,omitempty" doc:"The instrument."`
	Interval  bool `json:"interval,omitempty" doc:"The timeframe."`
}

// check refuses a doc whose panes do not fill its grid (FR-CHART-09).
func (d layoutDoc) check() error {
	want := 4
	if d.Grid != "2x2" {
		want, _ = strconv.Atoi(cmp.Or(d.Grid, "1"))
	}
	if len(d.Panes) != want {
		return invalidField("body.doc.panes", fmt.Sprintf("must be %d for the grid %s", want, cmp.Or(d.Grid, "1")), len(d.Panes))
	}
	return nil
}

type layout struct {
	ID            string    `json:"id" format:"uuid"`
	Name          string    `json:"name"`
	Doc           layoutDoc `json:"doc"`
	SchemaVersion int32     `json:"schemaVersion" doc:"Version of the doc's schema."`
	Default       bool      `json:"default" doc:"Whether it opens on start."`
	Drawings      int       `json:"drawings" doc:"How many drawings it holds, on every instrument."`
	Access        string    `json:"access" enum:"owner,edit,read" doc:"What the caller may do: as its owner, edit it as shared with them, or only read it."`
	Version       int32     `json:"version" doc:"The stored version, also sent as the ETag."`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type layoutPage struct {
	Items         []layout `json:"items" doc:"By name."`
	NextPageToken string   `json:"nextPageToken,omitempty" doc:"Absent on the last page."`
}

type layoutsInput struct {
	PageSize  int    `query:"pageSize" minimum:"1" maximum:"500" default:"50"`
	PageToken string `query:"pageToken" doc:"The nextPageToken of the previous page."`
}

type layoutInput struct {
	ID string `path:"id" format:"uuid"`
}

type createLayoutInput struct {
	Body struct {
		ID               string    `json:"id" format:"uuid" doc:"Made by the client, so a retry cannot create it twice."`
		Name             string    `json:"name" minLength:"1" maxLength:"80" doc:"Unique per owner whatever its case."`
		Doc              layoutDoc `json:"doc"`
		Default          bool      `json:"default,omitempty"`
		CopyDrawingsFrom string    `json:"copyDrawingsFrom,omitempty" format:"uuid" doc:"A layout whose drawings are copied into the new one."`
	}
}

type patchLayoutInput struct {
	ID      string `path:"id" format:"uuid"`
	IfMatch string `header:"If-Match" doc:"The ETag of the version the change was made to; required."`
	Body    struct {
		Name    *string    `json:"name,omitempty" minLength:"1" maxLength:"80"`
		Doc     *layoutDoc `json:"doc,omitempty" doc:"Replaces the document as a whole."`
		Default *bool      `json:"default,omitempty" enum:"true" doc:"Makes it the default; another layout is made the default to unset it."`
	} `contentType:"application/merge-patch+json"`
}

type layoutOutput struct {
	ETag string `header:"ETag"`
	Body layout
}

// layoutConflict is a 412 Problem Details carrying the layout as stored, so the
// client can reconcile without reading it again.
type layoutConflict struct {
	Problem
	Layout layout `json:"layout"`
}

func registerLayouts(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "listLayouts",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/layouts",
		Summary:     "Layouts",
		Description: "Returns the caller's layouts by name. An owner always has one: the first read creates \"Untitled\" if there is none.",
		Tags:        []string{"Layouts"},
		Errors:      []int{http.StatusBadRequest},
	}, func(ctx context.Context, in *layoutsInput) (*struct{ Body layoutPage }, error) {
		after := ""
		if in.PageToken != "" {
			b, err := base64.RawURLEncoding.DecodeString(in.PageToken)
			if err != nil {
				return nil, huma.Error400BadRequest("invalid page token")
			}
			after = string(b)
		}
		ls, err := s.Workspace.Layouts(ctx, owner(ctx), after, in.PageSize+1, firstInstrument(s))
		if err != nil {
			s.Log.ErrorContext(ctx, "list layouts", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		page := layoutPage{Items: []layout{}}
		if len(ls) > in.PageSize {
			ls = ls[:in.PageSize]
			page.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(workspace.NameKey(ls[len(ls)-1].Name)))
		}
		for _, l := range ls {
			out, err := toLayout(l)
			if err != nil {
				s.Log.ErrorContext(ctx, "read layout", logx.KeyErr, err)
				return nil, huma.Error500InternalServerError("")
			}
			page.Items = append(page.Items, out)
		}
		return &struct{ Body layoutPage }{page}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID:   "createLayout",
		Metadata:      allow(member),
		Method:        http.MethodPost,
		Path:          "/api/v1/layouts",
		Summary:       "Create a layout",
		Description:   "Creates a layout, with copies of another's drawings when copyDrawingsFrom is set.",
		Tags:          []string{"Layouts"},
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *createLayoutInput) (*layoutOutput, error) {
		lid, err := id.Parse(in.Body.ID)
		if err != nil {
			return nil, invalidField("body.id", "must be a UUID", in.Body.ID)
		}
		var from *id.ID
		if in.Body.CopyDrawingsFrom != "" {
			f, err := id.Parse(in.Body.CopyDrawingsFrom)
			if err != nil {
				return nil, invalidField("body.copyDrawingsFrom", "must be a UUID", in.Body.CopyDrawingsFrom)
			}
			from = &f
		}
		if err := in.Body.Doc.check(); err != nil {
			return nil, err
		}
		doc, err := json.Marshal(in.Body.Doc)
		if err != nil {
			return nil, err
		}
		l, err := s.Workspace.CreateLayout(ctx, owner(ctx),
			workspace.Layout{ID: lid, Name: in.Body.Name, Doc: doc, Default: in.Body.Default}, from)
		switch {
		case errors.Is(err, workspace.ErrVersionMismatch):
			return nil, huma.Error409Conflict("a layout with this id exists")
		case errors.Is(err, workspace.ErrNotFound):
			return nil, huma.Error404NotFound("no layout " + in.Body.CopyDrawingsFrom + " to copy drawings from")
		}
		return layoutResponse(ctx, s, l, err, in.Body.Name)
	})
	huma.Register(api, huma.Operation{
		OperationID: "getLayout",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/layouts/{id}",
		Summary:     "Layout",
		Tags:        []string{"Layouts"},
		Errors:      []int{http.StatusNotFound},
	}, func(ctx context.Context, in *layoutInput) (*layoutOutput, error) {
		lid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no layout " + in.ID)
		}
		l, err := s.Workspace.Layout(ctx, owner(ctx), lid)
		return layoutResponse(ctx, s, l, err, "")
	})
	huma.Register(api, huma.Operation{
		OperationID: "updateLayout",
		Metadata:    allow(member),
		Method:      http.MethodPatch,
		Path:        "/api/v1/layouts/{id}",
		Summary:     "Change a layout",
		Description: "Renames a layout, replaces its document or makes it the default, as a JSON Merge Patch. " +
			"If-Match must name the stored version: without it the answer is 428, and for another version 412, whose body holds the layout as stored.",
		Tags:   []string{"Layouts"},
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Responses: map[string]*huma.Response{"412": {
			Description: "The change was made to a version no longer stored",
			Content: map[string]*huma.MediaType{"application/problem+json": {
				Schema: api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[layoutConflict](), true, "LayoutConflict"),
			}},
		}},
	}, func(ctx context.Context, in *patchLayoutInput) (*layoutOutput, error) {
		lid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no layout " + in.ID)
		}
		expected, err := ifMatchVersion(in.IfMatch)
		if err != nil {
			return nil, err
		}
		p := workspace.LayoutPatch{Name: in.Body.Name, Default: in.Body.Default}
		if in.Body.Doc != nil {
			if err := in.Body.Doc.check(); err != nil {
				return nil, err
			}
			if p.Doc, err = json.Marshal(in.Body.Doc); err != nil {
				return nil, err
			}
		}
		name := ""
		if p.Name != nil {
			name = *p.Name
		}
		l, err := s.Workspace.UpdateLayout(ctx, owner(ctx), lid, expected, p)
		if errors.Is(err, workspace.ErrVersionMismatch) {
			stored, err := s.Workspace.Layout(ctx, owner(ctx), lid)
			if err == nil {
				var out layout
				if out, err = toLayout(stored); err == nil {
					p, _ := huma.NewError(http.StatusPreconditionFailed, "the layout changed elsewhere").(*Problem)
					return nil, &layoutConflict{Problem: *p, Layout: out}
				}
			}
			return layoutResponse(ctx, s, stored, err, "")
		}
		return layoutResponse(ctx, s, l, err, name)
	})
	huma.Register(api, huma.Operation{
		OperationID:   "deleteLayout",
		Metadata:      allow(member),
		Method:        http.MethodDelete,
		Path:          "/api/v1/layouts/{id}",
		Summary:       "Delete a layout",
		Description:   "Deletes a layout and its drawings. If it was the default, the most recently changed other layout becomes the default. An owner's last layout cannot be deleted (409), and only its owner deletes it (403).",
		Tags:          []string{"Layouts"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *layoutInput) (*struct{}, error) {
		lid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no layout " + in.ID)
		}
		err = s.Workspace.DeleteLayout(ctx, owner(ctx), lid)
		switch {
		case errors.Is(err, workspace.ErrNotFound):
			return nil, huma.Error404NotFound("no layout " + in.ID)
		case errors.Is(err, workspace.ErrLastLayout):
			return nil, huma.Error409Conflict("the last layout cannot be deleted")
		case errors.Is(err, workspace.ErrForbidden):
			return nil, huma.Error403Forbidden("only its owner deletes a layout")
		case err != nil:
			s.Log.ErrorContext(ctx, "delete layout", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		if err := s.Alerts.Redraw(ctx, owner(ctx), lid, nil); err != nil {
			s.Log.ErrorContext(ctx, "delete the alerts on a layout's drawings", logx.KeyErr, err)
			s.Reconciler.Owner(owner(ctx))
		}
		return &struct{}{}, nil
	})
}

// layoutResponse answers with l, or with the problem err maps to.
func layoutResponse(ctx context.Context, s Services, l workspace.Layout, err error, name string) (*layoutOutput, error) {
	var invalid *workspace.ValidationError
	switch {
	case errors.As(err, &invalid):
		return nil, invalidField(invalid.Field, invalid.Message, nil)
	case errors.Is(err, workspace.ErrNotFound):
		return nil, huma.Error404NotFound("no such layout")
	case errors.Is(err, workspace.ErrForbidden):
		return nil, huma.Error403Forbidden("this layout is shared with you read-only, and only its owner makes it a default")
	case errors.Is(err, workspace.ErrNameTaken):
		return nil, huma.Error409Conflict("a layout named "+strconv.Quote(strings.TrimSpace(name))+" exists",
			&huma.ErrorDetail{Location: "body.name", Message: "is used by another layout", Value: name})
	case err != nil:
		s.Log.ErrorContext(ctx, "layout", logx.KeyErr, err)
		return nil, huma.Error500InternalServerError("")
	}
	out, err := toLayout(l)
	if err != nil {
		s.Log.ErrorContext(ctx, "read layout", logx.KeyErr, err)
		return nil, huma.Error500InternalServerError("")
	}
	return &layoutOutput{ETag: strconv.Quote(strconv.Itoa(int(l.Version))), Body: out}, nil
}

func invalidField(at, message string, v any) error {
	return huma.Error422UnprocessableEntity(message, &huma.ErrorDetail{Location: at, Message: message, Value: v})
}

func toLayout(l workspace.Layout) (layout, error) {
	out := layout{
		ID: l.ID.String(), Name: l.Name, SchemaVersion: l.SchemaVersion, Default: l.Default, Drawings: l.Drawings, Access: string(l.Access),
		Version: l.Version, CreatedAt: time.UnixMilli(l.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(l.UpdatedAt).UTC(),
	}
	return out, json.Unmarshal(l.Doc, &out.Doc)
}

// firstInstrument picks what an owner's first layout opens: the first item of
// their first watchlist.
func firstInstrument(s Services) func(context.Context) string {
	return func(ctx context.Context) string { return firstItems(s)(ctx)[0] }
}
