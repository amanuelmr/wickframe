// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

type alertOperand struct {
	Kind      string         `json:"kind" enum:"price,indicator,value,line" doc:"price: the bar's close, or the last trade on a forming bar; indicator: an output, as the chart shows it; value: a constant; line: a straight line through two points, from the earlier one on."`
	Value     *float64       `json:"value,omitempty" doc:"A value's number."`
	Indicator string         `json:"indicator,omitempty" doc:"An indicator's ID, from GET /indicators."`
	Params    map[string]any `json:"params,omitempty" doc:"An indicator's parameters; defaults where left out."`
	Output    string         `json:"output,omitempty" doc:"An indicator's output ID."`
	Line      []anchor       `json:"line,omitempty" maxItems:"2" doc:"A line's two points, the earlier first."`
}

type alertDrawing struct {
	Layout string `json:"layout" format:"uuid"`
	ID     string `json:"id" format:"uuid"`
}

type alertCondition struct {
	Op      string        `json:"op" enum:"crosses_above,crosses_below,crosses,greater_than,less_than,enters_channel,exits_channel,moves_up_pct,moves_down_pct"`
	A       alertOperand  `json:"a" doc:"The subject; the price for a move."`
	B       *alertOperand `json:"b,omitempty" doc:"What a compares with or crosses; a channel's lower bound."`
	Upper   *alertOperand `json:"upper,omitempty" doc:"A channel's upper bound."`
	Percent float64       `json:"percent,omitempty" doc:"A move's size, in percent."`
	Bars    int           `json:"bars,omitempty" doc:"How many closed bars back a move is measured from, 1 to 1000."`
	Drawing *alertDrawing `json:"drawing,omitempty" doc:"A drawing of the instrument that b and upper follow, set from it: a horizontal line, trend line or ray with a crossing or comparison, or a rectangle with enters_channel or exits_channel. Moving the drawing changes them and starts the evaluation over; deleting it deletes the alert."`
}

// AlertSettings are what a user sets on an alert; exported so huma merges it
// into the types that embed it.
type AlertSettings struct {
	Name         string         `json:"name" minLength:"1" maxLength:"80"`
	Instrument   string         `json:"instrument" doc:"Instrument key, such as binance:BTCUSDT."`
	TF           string         `json:"tf" enum:"1m,3m,5m,15m,30m,1h,2h,4h,6h,12h,1D,1W,1M"`
	Condition    alertCondition `json:"condition"`
	Policy       string         `json:"policy" enum:"once,once_per_bar,once_per_bar_close,every_time" doc:"once disables the alert when it fires; once_per_bar fires once a bar; once_per_bar_close on closed bars only; every_time on each edge, re-arming after rearmSeconds once the condition has been false."`
	RearmSeconds int            `json:"rearmSeconds,omitempty" doc:"every_time only: at least 10."`
	ExpiresAt    *time.Time     `json:"expiresAt,omitempty" doc:"When the alert stops; never when absent."`
	Channels     []string       `json:"channels,omitempty" maxItems:"10" doc:"Your notification channels' IDs to notify, besides the app."`
	Message      string         `json:"message,omitempty" maxLength:"2000" doc:"The notification's Go text/template, with .Alert.Name, .Instrument, .Timeframe, .Price, .Values, .Time, .Late and .URL, and the functions num, fixed and utc; a default when absent."`
}

type alertBody struct {
	ID string `json:"id" format:"uuid"`
	AlertSettings
	Status    string    `json:"status" enum:"active,paused,expired" doc:"paused also when a once alert has fired."`
	Version   int32     `json:"version" doc:"The stored version, also sent as the ETag."`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type alertOutput struct {
	ETag string `header:"ETag"`
	Body alertBody
}

type alertPage struct {
	Items         []alertBody `json:"items" doc:"Newest first."`
	NextPageToken string      `json:"nextPageToken,omitempty" doc:"Absent on the last page."`
}

type alertEventValues struct {
	A     *float64 `json:"a" doc:"Null when not available, such as an indicator warming up."`
	B     *float64 `json:"b"`
	Upper *float64 `json:"upper"`
	Ref   *float64 `json:"ref" doc:"A move's close, bars back."`
}

type alertEvent struct {
	ID      string           `json:"id" format:"uuid"`
	BarT    int64            `json:"barT" doc:"The bar it fired on, Unix ms UTC."`
	FiredAt time.Time        `json:"firedAt"`
	Values  alertEventValues `json:"values"`
	Late    bool             `json:"late" doc:"On a bar recovered after an outage or a restart."`
}

type alertEventPage struct {
	Items         []alertEvent `json:"items" doc:"Newest first."`
	NextPageToken string       `json:"nextPageToken,omitempty" doc:"Absent on the last page."`
}

type alertIDInput struct {
	ID string `path:"id" format:"uuid"`
}

// PageInput is a cursor page's query; exported so huma reads it where it is
// embedded.
type PageInput struct {
	PageSize  int    `query:"pageSize" minimum:"1" maximum:"200" default:"50"`
	PageToken string `query:"pageToken" doc:"From the previous page's nextPageToken."`
}

func pageCursor(token string) (id.ID, error) {
	var before id.ID
	if token == "" {
		return before, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) != len(before) {
		return before, huma.Error400BadRequest("pageToken is not one this API gave")
	}
	return id.ID(b), nil
}

func pageToken(last id.ID) string { return base64.RawURLEncoding.EncodeToString(last[:]) }

func fromOperand(o alertOperand) alert.Operand {
	out := alert.Operand{Kind: alert.OperandKind(o.Kind), Indicator: o.Indicator, Params: o.Params, Output: o.Output}
	for _, p := range o.Line {
		out.Line = append(out.Line, alert.Point(p))
	}
	if o.Value != nil {
		out.Value = *o.Value
	}
	return out
}

func toOperand(o alert.Operand) alertOperand {
	out := alertOperand{Kind: string(o.Kind), Indicator: o.Indicator, Params: o.Params, Output: o.Output}
	for _, p := range o.Line {
		out.Line = append(out.Line, anchor(p))
	}
	if o.Kind == alert.Value {
		v := o.Value
		out.Value = &v
	}
	return out
}

// fromSettings turns settings into an alert, checking the instrument exists.
func fromSettings(ctx context.Context, s Services, in AlertSettings) (alert.Alert, error) {
	tf, _ := marketdata.ParseTimeframe(in.TF)
	if _, err := instrumentByKey(ctx, s, in.Instrument); err != nil {
		var p *Problem
		if errors.As(err, &p) && p.Status == http.StatusNotFound {
			return alert.Alert{}, invalidField("body.instrument", "is not an instrument of a configured source", in.Instrument)
		}
		return alert.Alert{}, err
	}
	a := alert.Alert{
		Name: in.Name, Instrument: in.Instrument, TF: tf, Policy: alert.Policy(in.Policy),
		Rearm: time.Duration(in.RearmSeconds) * time.Second,
		Condition: alert.Condition{
			Op: alert.Op(in.Condition.Op), A: fromOperand(in.Condition.A), Percent: in.Condition.Percent, Bars: in.Condition.Bars,
		},
	}
	if in.Condition.B != nil {
		b := fromOperand(*in.Condition.B)
		a.Condition.B = &b
	}
	if in.Condition.Upper != nil {
		u := fromOperand(*in.Condition.Upper)
		a.Condition.Upper = &u
	}
	if d := in.Condition.Drawing; d != nil {
		if err := drawAlert(ctx, s, &a.Condition, a.Instrument, *d); err != nil {
			return alert.Alert{}, err
		}
	}
	if in.ExpiresAt != nil {
		a.ExpiresAt = in.ExpiresAt.UnixMilli()
	}
	a.Message = in.Message
	for i, c := range in.Channels {
		cid, err := id.Parse(c)
		if err != nil {
			return alert.Alert{}, invalidField(fmt.Sprintf("body.channels[%d]", i), "is not a channel ID", c)
		}
		a.Channels = append(a.Channels, cid)
	}
	return a, nil
}

// drawAlert binds c to one of the owner's drawings of the instrument.
func drawAlert(ctx context.Context, s Services, c *alert.Condition, instrument string, in alertDrawing) error {
	notOne := invalidField("body.condition.drawing", "is not one of your drawings of the instrument", in)
	layout, err1 := id.Parse(in.Layout)
	did, err2 := id.Parse(in.ID)
	if err1 != nil || err2 != nil {
		return notOne
	}
	sh, err := DrawingShapes{s.Workspace}.Shape(ctx, owner(ctx), layout, did, instrument)
	if errors.Is(err, alert.ErrNotFound) {
		return notOne
	} else if err != nil {
		return fmt.Errorf("drawings for an alert: %w", err)
	}
	c.Drawing = &alert.DrawingRef{Layout: layout, ID: did}
	if err := c.Draw(sh); err != nil {
		var v *alert.ValidationError
		if errors.As(err, &v) {
			return invalidField(v.Field, v.Message, in)
		}
		return err
	}
	return nil
}

func shape(d workspace.Drawing) alert.Shape {
	s := alert.Shape{Tool: string(d.Tool)}
	for _, a := range d.Anchors {
		s.Points = append(s.Points, alert.Point(a))
	}
	return s
}

// DrawingShapes gives the alert engine the shapes of drawings.
type DrawingShapes struct{ Workspace *workspace.Service }

// Shape implements alert.Drawings. An alert follows only drawings of its
// owner's own layouts: a change to a shared layout redraws its owner's alerts.
func (d DrawingShapes) Shape(ctx context.Context, owner, layout, drawing id.ID, instrument string) (alert.Shape, error) {
	if a, err := d.Workspace.AccessOf(ctx, workspace.KindLayout, layout, owner); err == nil && a != workspace.AccessOwner {
		return alert.Shape{}, alert.ErrNotFound
	}
	ds, err := d.Workspace.Drawings(ctx, owner, layout, instrument)
	if errors.Is(err, workspace.ErrNotFound) {
		return alert.Shape{}, alert.ErrNotFound
	} else if err != nil {
		return alert.Shape{}, err
	}
	i := slices.IndexFunc(ds, func(x workspace.Drawing) bool { return x.ID == drawing })
	if i < 0 {
		return alert.Shape{}, alert.ErrNotFound
	}
	return shape(ds[i]), nil
}

func toSettings(a alert.Alert) AlertSettings {
	out := AlertSettings{
		Name: a.Name, Instrument: a.Instrument, TF: a.TF.String(), Policy: string(a.Policy), RearmSeconds: int(a.Rearm.Seconds()),
		Condition: alertCondition{Op: string(a.Condition.Op), A: toOperand(a.Condition.A), Percent: a.Condition.Percent, Bars: a.Condition.Bars},
	}
	if a.Condition.B != nil {
		b := toOperand(*a.Condition.B)
		out.Condition.B = &b
	}
	if a.Condition.Upper != nil {
		u := toOperand(*a.Condition.Upper)
		out.Condition.Upper = &u
	}
	if d := a.Condition.Drawing; d != nil {
		out.Condition.Drawing = &alertDrawing{Layout: d.Layout.String(), ID: d.ID.String()}
	}
	if a.ExpiresAt != 0 {
		at := time.UnixMilli(a.ExpiresAt).UTC()
		out.ExpiresAt = &at
	}
	out.Message = a.Message
	for _, c := range a.Channels {
		out.Channels = append(out.Channels, c.String())
	}
	return out
}

func toAlertBody(a alert.Alert, now time.Time) alertBody {
	status := "paused"
	switch {
	case a.Expired(now):
		status = "expired"
	case a.Enabled:
		status = "active"
	}
	return alertBody{
		ID: a.ID.String(), AlertSettings: toSettings(a), Status: status, Version: a.Version,
		CreatedAt: time.UnixMilli(a.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(a.UpdatedAt).UTC(),
	}
}

func num(n alert.Num) *float64 {
	if math.IsNaN(float64(n)) {
		return nil
	}
	f := float64(n)
	return &f
}

// alertResponse answers with a, or with the problem err maps to.
func alertResponse(ctx context.Context, s Services, a alert.Alert, err error, what string) (*alertOutput, error) {
	var v *alert.ValidationError
	switch {
	case errors.As(err, &v):
		return nil, invalidField(v.Field, v.Message, nil)
	case errors.Is(err, alert.ErrNotFound):
		return nil, huma.Error404NotFound("no such alert")
	case errors.Is(err, alert.ErrVersionMismatch):
		return nil, huma.Error412PreconditionFailed("the alert changed elsewhere")
	case err != nil:
		s.Log.ErrorContext(ctx, what, logx.KeyErr, err)
		return nil, huma.Error500InternalServerError("")
	}
	return &alertOutput{ETag: etag(a.Version), Body: toAlertBody(a, s.Clock.Now())}, nil
}

func registerAlerts(api huma.API, s Services) {
	scope := allowScope(member, identity.ScopeAlerts)
	parse := func(raw string) (id.ID, error) {
		aid, err := id.Parse(raw)
		if err != nil {
			return aid, huma.Error404NotFound("no such alert")
		}
		return aid, nil
	}
	huma.Register(api, huma.Operation{
		OperationID: "listAlerts", Method: http.MethodGet, Path: "/api/v1/alerts",
		Summary: "List your alerts", Tags: []string{"Alerts"}, Errors: []int{http.StatusBadRequest}, Metadata: scope,
	}, func(ctx context.Context, in *PageInput) (*struct{ Body alertPage }, error) {
		before, err := pageCursor(in.PageToken)
		if err != nil {
			return nil, err
		}
		as, err := s.Alerts.Alerts(ctx, owner(ctx), before, in.PageSize+1)
		if err != nil {
			s.Log.ErrorContext(ctx, "list alerts", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := &struct{ Body alertPage }{}
		if len(as) > in.PageSize {
			as = as[:in.PageSize]
			out.Body.NextPageToken = pageToken(as[len(as)-1].ID)
		}
		out.Body.Items = make([]alertBody, len(as))
		for i, a := range as {
			out.Body.Items[i] = toAlertBody(a, s.Clock.Now())
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "createAlert", Method: http.MethodPost, Path: "/api/v1/alerts", DefaultStatus: http.StatusCreated,
		Summary:     "Create an alert",
		Description: "Creates an enabled alert, which the server evaluates on every update of its instrument's timeframe, whether or not a browser is open.",
		Tags:        []string{"Alerts"}, Errors: []int{http.StatusUnprocessableEntity}, Metadata: scope,
	}, func(ctx context.Context, in *struct{ Body AlertSettings }) (*alertOutput, error) {
		a, err := fromSettings(ctx, s, in.Body)
		if err != nil {
			return nil, err
		}
		a, err = s.Alerts.Create(ctx, owner(ctx), a)
		return alertResponse(ctx, s, a, err, "create alert")
	})
	huma.Register(api, huma.Operation{
		OperationID: "getAlert", Method: http.MethodGet, Path: "/api/v1/alerts/{id}",
		Summary: "An alert", Tags: []string{"Alerts"}, Errors: []int{http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *alertIDInput) (*alertOutput, error) {
		aid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		a, err := s.Alerts.Alert(ctx, owner(ctx), aid)
		return alertResponse(ctx, s, a, err, "read alert")
	})
	huma.Register(api, huma.Operation{
		OperationID: "updateAlert", Method: http.MethodPut, Path: "/api/v1/alerts/{id}",
		Summary: "Change an alert",
		Description: "Replaces an alert's settings. Changing what it evaluates starts its evaluation over. " +
			"If-Match must name the stored version: without it the answer is 428, and for another version 412.",
		Tags:     []string{"Alerts"},
		Errors:   []int{http.StatusNotFound, http.StatusPreconditionFailed, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Metadata: scope,
	}, func(ctx context.Context, in *struct {
		ID      string `path:"id" format:"uuid"`
		IfMatch string `header:"If-Match" doc:"The stored version; required."`
		Body    AlertSettings
	},
	) (*alertOutput, error) {
		aid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		expected, err := ifMatchVersion(in.IfMatch)
		if err != nil {
			return nil, err
		}
		a, err := fromSettings(ctx, s, in.Body)
		if err != nil {
			return nil, err
		}
		a, err = s.Alerts.Update(ctx, owner(ctx), aid, expected, a)
		return alertResponse(ctx, s, a, err, "update alert")
	})
	huma.Register(api, huma.Operation{
		OperationID: "deleteAlert", Method: http.MethodDelete, Path: "/api/v1/alerts/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete an alert", Description: "Deletes an alert with its history.",
		Tags: []string{"Alerts"}, Errors: []int{http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *alertIDInput) (*struct{}, error) {
		aid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		if _, err := alertResponse(ctx, s, alert.Alert{}, s.Alerts.Delete(ctx, owner(ctx), aid), "delete alert"); err != nil {
			return nil, err
		}
		return &struct{}{}, nil
	})
	for _, verb := range []struct {
		op, path, summary string
		enabled           bool
	}{
		{"pauseAlert", ":pause", "Pause an alert", false},
		{"resumeAlert", ":resume", "Resume an alert, starting its evaluation over", true},
	} {
		huma.Register(api, huma.Operation{
			OperationID: verb.op, Method: http.MethodPost, Path: "/api/v1/alerts/{id}" + verb.path,
			Summary: verb.summary, Tags: []string{"Alerts"}, Errors: []int{http.StatusNotFound, http.StatusUnprocessableEntity}, Metadata: scope,
		}, func(ctx context.Context, in *alertIDInput) (*alertOutput, error) {
			aid, err := parse(in.ID)
			if err != nil {
				return nil, err
			}
			a, err := s.Alerts.SetEnabled(ctx, owner(ctx), aid, verb.enabled)
			return alertResponse(ctx, s, a, err, verb.op)
		})
	}
	huma.Register(api, huma.Operation{
		OperationID: "listAlertEvents", Method: http.MethodGet, Path: "/api/v1/alerts/{id}/events",
		Summary: "An alert's history", Description: "Returns an alert's firings, newest first.",
		Tags: []string{"Alerts"}, Errors: []int{http.StatusBadRequest, http.StatusNotFound}, Metadata: scope,
	}, func(ctx context.Context, in *struct {
		ID string `path:"id" format:"uuid"`
		PageInput
	},
	) (*struct{ Body alertEventPage }, error) {
		aid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		before, err := pageCursor(in.PageToken)
		if err != nil {
			return nil, err
		}
		es, err := s.Alerts.Events(ctx, owner(ctx), aid, before, in.PageSize+1)
		if err != nil {
			_, err = alertResponse(ctx, s, alert.Alert{}, err, "list alert events")
			return nil, err
		}
		out := &struct{ Body alertEventPage }{}
		if len(es) > in.PageSize {
			es = es[:in.PageSize]
			out.Body.NextPageToken = pageToken(es[len(es)-1].ID)
		}
		out.Body.Items = make([]alertEvent, len(es))
		for i, e := range es {
			out.Body.Items[i] = alertEvent{
				ID: e.ID.String(), BarT: e.BarT, FiredAt: time.UnixMilli(e.FiredAt).UTC(), Late: e.Late,
				Values: alertEventValues{A: num(e.Values.A), B: num(e.Values.B), Upper: num(e.Values.Upper), Ref: num(e.Values.Ref)},
			}
		}
		return out, nil
	})
}
