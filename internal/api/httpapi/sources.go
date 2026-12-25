// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// sourceTestTimeout bounds testing a source.
var sourceTestTimeout = 15 * time.Second

type connectorType struct {
	ID        string         `json:"id" doc:"What a source's connector names."`
	Name      string         `json:"name"`
	TermsURL  string         `json:"termsURL" doc:"The source's terms of use."`
	Freshness string         `json:"freshness" doc:"realtime, eod or delayed(<duration>)."`
	Settings  map[string]any `json:"settings" doc:"JSON Schema of the settings, the secret ones marked writeOnly: a source sets those in credentials."`
}

type secretState struct {
	Configured bool   `json:"configured"`
	Last4      string `json:"last4,omitempty" doc:"The value's last 4 characters, for a value long enough not to be given away by them."`
}

type sourceStatus struct {
	State     string     `json:"state" enum:"connected,connecting,error,disabled"`
	RetryAt   *time.Time `json:"retryAt,omitempty" doc:"When a failed stream, or a failed catalogue sync, is tried again."`
	LastError string     `json:"lastError,omitempty"`
}

type source struct {
	ID          string                 `json:"id" format:"uuid"`
	Slug        string                 `json:"slug" doc:"The part of an instrument key before the colon; it never changes."`
	Connector   string                 `json:"connector" doc:"The connector type, such as binance; it never changes."`
	Name        string                 `json:"name" doc:"Display name."`
	TermsURL    string                 `json:"termsURL" doc:"The source's terms of use, shown wherever its data is."`
	Freshness   string                 `json:"freshness" doc:"realtime, eod or delayed(<duration>)."`
	Coverage    string                 `json:"coverage,omitempty" doc:"The part of the market the data covers, when not all of it, such as IEX only."`
	Enabled     bool                   `json:"enabled"`
	Settings    map[string]string      `json:"settings" doc:"The settings that are not secret."`
	Credentials map[string]secretState `json:"credentials" doc:"The secret settings that are set; their values are never returned."`
	Status      sourceStatus           `json:"status"`
	Version     int32                  `json:"version" doc:"The stored version, also sent as the ETag."`
	CreatedAt   time.Time              `json:"createdAt"`
	UpdatedAt   time.Time              `json:"updatedAt"`
}

type sourceList struct {
	Items []source `json:"items" doc:"Every source, enabled or not, ordered by slug."`
}

type sourceInput struct {
	ID string `path:"id" format:"uuid"`
}

type sourceOutput struct {
	ETag string `header:"ETag"`
	Body source
}

type createSourceInput struct {
	Body struct {
		Connector   string            `json:"connector" minLength:"1"`
		Name        string            `json:"name,omitempty" maxLength:"64" doc:"The connector's name when absent."`
		Slug        string            `json:"slug,omitempty" pattern:"^[a-z][a-z0-9-]{0,31}$" doc:"The connector's ID, or with -2, -3 and so on if taken, when absent. A deleted source's slug can only be taken by a source of the same connector."`
		Settings    map[string]string `json:"settings,omitempty"`
		Credentials map[string]string `json:"credentials,omitempty" doc:"The secret settings, write-only."`
		Enabled     *bool             `json:"enabled,omitempty" doc:"True when absent."`
	}
}

type patchSourceInput struct {
	ID      string `path:"id" format:"uuid"`
	IfMatch string `header:"If-Match" doc:"The ETag of the version the change was made to; required."`
	Body    struct {
		Connector   *string           `json:"connector,omitempty" doc:"Cannot change: anything but the stored connector is a 422."`
		Slug        *string           `json:"slug,omitempty" doc:"Cannot change: anything but the stored slug is a 422."`
		Name        *string           `json:"name,omitempty" minLength:"1" maxLength:"64"`
		Settings    map[string]string `json:"settings,omitempty" doc:"Replaces the settings as a whole."`
		Credentials map[string]string `json:"credentials,omitempty" doc:"The secret settings to set, write-only: one left out keeps its value, and one set to \"\" is removed."`
		Enabled     *bool             `json:"enabled,omitempty" doc:"Disabling stops the source and keeps its candles."`
	} `contentType:"application/merge-patch+json"`
}

type deleteSourceInput struct {
	ID    string `path:"id" format:"uuid"`
	Force bool   `query:"force" doc:"Deletes the source even if watchlists or layouts use it; they then show its instruments as not configured."`
}

type sourceConflict struct {
	Problem
	Source source `json:"source"`
}

type sourceTest struct {
	OK          bool   `json:"ok"`
	Instruments int    `json:"instruments" doc:"How many active instruments the source lists."`
	Symbol      string `json:"symbol" doc:"The instrument whose newest bar was read."`
	CandleT     int64  `json:"candleT" doc:"That bar's open time, Unix ms UTC."`
}

func registerSources(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "listConnectors",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/connectors",
		Summary:     "Connector types",
		Description: "The connector types a source can use, with their settings' schemas.",
		Tags:        []string{"Sources"},
	}, func(context.Context, *struct{}) (*struct {
		Body struct {
			Items []connectorType `json:"items" doc:"By ID."`
		}
	}, error,
	) {
		out := &struct {
			Body struct {
				Items []connectorType `json:"items" doc:"By ID."`
			}
		}{}
		out.Body.Items = []connectorType{}
		for _, t := range s.Sources.Types() {
			out.Body.Items = append(out.Body.Items, connectorType{
				ID: t.Info.ID, Name: t.Info.Name, TermsURL: t.Info.TermsURL, Freshness: string(t.Info.Freshness), Settings: t.Schema(),
			})
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "listSources",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/sources",
		Summary:     "Data sources",
		Description: "Every data source, with its status.",
		Tags:        []string{"Sources"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body sourceList }, error) {
		all, err := s.Sources.Sources(ctx)
		if err != nil {
			s.Log.ErrorContext(ctx, "list sources", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := &struct{ Body sourceList }{sourceList{Items: make([]source, 0, len(all))}}
		for _, src := range all {
			out.Body.Items = append(out.Body.Items, toSource(s, src))
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID:   "createSource",
		Metadata:      allow(admin),
		Method:        http.MethodPost,
		Path:          "/api/v1/sources",
		Summary:       "Add a data source",
		Description:   "Stores a source and starts it if enabled. A slug in use, or once used by a source of another connector, is a 409.",
		Tags:          []string{"Sources"},
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *createSourceInput) (*sourceOutput, error) {
		enabled := in.Body.Enabled == nil || *in.Body.Enabled
		src, err := s.Sources.Create(ctx, marketdata.SourceInput{
			Connector: in.Body.Connector, Name: in.Body.Name, Slug: in.Body.Slug, Settings: in.Body.Settings,
			Secrets: in.Body.Credentials, Enabled: enabled,
		})
		if err == nil {
			s.record(ctx, audit.Entry{
				Action: audit.SourceCreate, Target: "source:" + src.ID.String(), Outcome: audit.Success,
				Detail: map[string]string{"connector": src.Connector, "slug": src.Slug, "credentials": secretNames(in.Body.Credentials)},
			})
		}
		return sourceResponse(ctx, s, src, err, in.Body.Slug)
	})
	huma.Register(api, huma.Operation{
		OperationID: "getSource",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/sources/{id}",
		Summary:     "A data source",
		Tags:        []string{"Sources"},
		Errors:      []int{http.StatusNotFound},
	}, func(ctx context.Context, in *sourceInput) (*sourceOutput, error) {
		src, err := sourceByID(ctx, s, in.ID)
		return sourceResponse(ctx, s, src, err, "")
	})
	huma.Register(api, huma.Operation{
		OperationID: "updateSource",
		Metadata:    allow(admin),
		Method:      http.MethodPatch,
		Path:        "/api/v1/sources/{id}",
		Summary:     "Change a data source",
		Description: "Renames, reconfigures, enables or disables a source, as a JSON Merge Patch; the change applies without a restart. " +
			"If-Match must name the stored version: without it the answer is 428, and for another version 412, whose body holds the source as stored.",
		Tags:   []string{"Sources"},
		Errors: []int{http.StatusNotFound, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Responses: map[string]*huma.Response{"412": {
			Description: "The change was made to a version no longer stored",
			Content: map[string]*huma.MediaType{"application/problem+json": {
				Schema: api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[sourceConflict](), true, "SourceConflict"),
			}},
		}},
	}, func(ctx context.Context, in *patchSourceInput) (*sourceOutput, error) {
		expected, err := ifMatchVersion(in.IfMatch)
		if err != nil {
			return nil, err
		}
		cur, err := sourceByID(ctx, s, in.ID)
		if err != nil {
			return sourceResponse(ctx, s, cur, err, "")
		}
		if p := in.Body.Connector; p != nil && *p != cur.Connector {
			return nil, invalidField("body.connector", "a source's connector cannot change", *p)
		}
		if p := in.Body.Slug; p != nil && *p != cur.Slug {
			return nil, invalidField("body.slug", "a source's slug cannot change", *p)
		}
		up := marketdata.SourceInput{Connector: cur.Connector, Slug: cur.Slug, Name: cur.Name, Settings: in.Body.Settings, Secrets: in.Body.Credentials, Enabled: cur.Enabled}
		if up.Settings == nil {
			if err := json.Unmarshal(cur.Settings, &up.Settings); err != nil {
				return sourceResponse(ctx, s, cur, err, "")
			}
		}
		if in.Body.Name != nil {
			up.Name = *in.Body.Name
		}
		if in.Body.Enabled != nil {
			up.Enabled = *in.Body.Enabled
		}
		src, err := s.Sources.Update(ctx, cur.ID, expected, up)
		if errors.Is(err, marketdata.ErrVersionMismatch) {
			stored, err := s.Sources.Source(ctx, cur.ID)
			if err != nil {
				return sourceResponse(ctx, s, stored, err, "")
			}
			p, _ := huma.NewError(http.StatusPreconditionFailed, "the source changed elsewhere").(*Problem)
			return nil, &sourceConflict{Problem: *p, Source: toSource(s, stored)}
		}
		if err == nil {
			s.record(ctx, audit.Entry{
				Action: audit.SourceUpdate, Target: "source:" + src.ID.String(), Outcome: audit.Success,
				Detail: map[string]string{"credentials": secretNames(in.Body.Credentials)},
			})
		}
		return sourceResponse(ctx, s, src, err, "")
	})
	huma.Register(api, huma.Operation{
		OperationID:   "deleteSource",
		Metadata:      allow(admin),
		Method:        http.MethodDelete,
		Path:          "/api/v1/sources/{id}",
		Summary:       "Delete a data source",
		Description:   "Stops and deletes a source; its instruments and candles stay. While watchlists or layouts use it, the answer is a 409 naming them, unless force is set.",
		Tags:          []string{"Sources"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *deleteSourceInput) (*struct{}, error) {
		src, err := sourceByID(ctx, s, in.ID)
		if err != nil {
			_, err = sourceResponse(ctx, s, src, err, "")
			return nil, err
		}
		if !in.Force {
			watchlists, layouts, err := s.Workspace.SourceUses(ctx, owner(ctx), src.Slug)
			if err != nil {
				s.Log.ErrorContext(ctx, "find what uses a source", logx.KeyErr, err)
				return nil, huma.Error500InternalServerError("")
			}
			if len(watchlists)+len(layouts) > 0 {
				var uses []error
				for _, w := range watchlists {
					uses = append(uses, &huma.ErrorDetail{Location: "watchlists", Message: "uses the source", Value: w})
				}
				for _, l := range layouts {
					uses = append(uses, &huma.ErrorDetail{Location: "layouts", Message: "uses the source", Value: l})
				}
				return nil, huma.Error409Conflict("watchlists or layouts use "+src.Slug+"; delete with force=true to show them as not configured", uses...)
			}
		}
		if err := s.Sources.Delete(ctx, src); err != nil {
			_, err = sourceResponse(ctx, s, src, err, "")
			return nil, err
		}
		s.record(ctx, audit.Entry{
			Action: audit.SourceDelete, Target: "source:" + src.ID.String(), Outcome: audit.Success,
			Detail: map[string]string{"slug": src.Slug},
		})
		return &struct{}{}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "testSource",
		Metadata:    allow(admin),
		Method:      http.MethodPost,
		Path:        "/api/v1/sources/{id}:test",
		Summary:     "Test a data source",
		Description: "Lists the source's instruments and reads one recent closed candle, with a connector of the test's own, within 15 seconds. " +
			"A failure is a 502 naming the step that failed, and running out of time a 504.",
		Tags:   []string{"Sources"},
		Errors: []int{http.StatusNotFound, http.StatusBadGateway, http.StatusGatewayTimeout},
	}, func(ctx context.Context, in *sourceInput) (*struct{ Body sourceTest }, error) {
		src, err := sourceByID(ctx, s, in.ID)
		if err != nil {
			_, err = sourceResponse(ctx, s, src, err, "")
			return nil, err
		}
		tctx, cancel := context.WithTimeout(ctx, sourceTestTimeout)
		defer cancel()
		res, err := s.Sources.Test(tctx, src)
		var failed *marketdata.TestError
		switch {
		case err != nil && tctx.Err() != nil && ctx.Err() == nil:
			return nil, huma.NewError(http.StatusGatewayTimeout, "the source did not answer within "+sourceTestTimeout.String())
		case errors.As(err, &failed):
			return nil, huma.NewError(http.StatusBadGateway, failed.Error(), &huma.ErrorDetail{Location: "step", Message: failed.Err.Error(), Value: failed.Step})
		case err != nil:
			s.Log.ErrorContext(ctx, "test source", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		return &struct{ Body sourceTest }{sourceTest{OK: true, Instruments: res.Instruments, Symbol: res.Symbol, CandleT: res.CandleT}}, nil
	})
}

func sourceByID(ctx context.Context, s Services, raw string) (marketdata.Source, error) {
	sid, err := id.Parse(raw)
	if err != nil {
		return marketdata.Source{}, marketdata.ErrNotFound
	}
	return s.Sources.Source(ctx, sid)
}

// sourceResponse answers with src, or with the problem err maps to.
func sourceResponse(ctx context.Context, s Services, src marketdata.Source, err error, slug string) (*sourceOutput, error) {
	switch {
	case errors.Is(err, marketdata.ErrInvalidSource):
		return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), marketdata.ErrInvalidSource.Error()+": "))
	case errors.Is(err, marketdata.ErrNotFound):
		return nil, huma.Error404NotFound("no such source")
	case errors.Is(err, marketdata.ErrSlugTaken):
		return nil, huma.Error409Conflict("slug "+strconv.Quote(slug)+" is used by another source",
			&huma.ErrorDetail{Location: "body.slug", Message: "is used by another source", Value: slug})
	case errors.Is(err, marketdata.ErrSlugConnector):
		return nil, huma.Error409Conflict("slug "+strconv.Quote(slug)+" was a source of another connector, whose instruments and candles keep it",
			&huma.ErrorDetail{Location: "body.slug", Message: "was a source of another connector", Value: slug})
	case err != nil:
		s.Log.ErrorContext(ctx, "source", logx.KeyErr, err)
		return nil, huma.Error500InternalServerError("")
	}
	return &sourceOutput{ETag: strconv.Quote(strconv.Itoa(int(src.Version))), Body: toSource(s, src)}, nil
}

func toSource(s Services, src marketdata.Source) source {
	out := source{
		ID: src.ID.String(), Slug: src.Slug, Connector: src.Connector, Name: src.Name, Enabled: src.Enabled,
		Settings: map[string]string{}, Credentials: map[string]secretState{}, Version: src.Version,
		CreatedAt: time.UnixMilli(src.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(src.UpdatedAt).UTC(),
	}
	if info, ok := s.Sources.Info(src); ok {
		out.TermsURL, out.Freshness, out.Coverage = info.TermsURL, string(info.Freshness), info.Coverage
	}
	_ = json.Unmarshal(src.Settings, &out.Settings)
	for k, last4 := range s.Sources.Hints(src) {
		out.Credentials[k] = secretState{Configured: true, Last4: last4}
	}
	st := s.Sources.Status(src.Slug)
	out.Status = sourceStatus{State: string(st.State), LastError: st.LastError}
	if !st.RetryAt.IsZero() {
		at := st.RetryAt.UTC()
		out.Status.RetryAt = &at
	}
	return out
}
