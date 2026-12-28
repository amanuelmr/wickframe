// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

type corporateAction struct {
	ExDate string  `json:"exDate" format:"date" doc:"The first trading day without it."`
	Kind   string  `json:"kind" enum:"split,dividend"`
	Value  float64 `json:"value" doc:"A split's shares after one share before, such as 4 for 4-for-1 or 0.1 for 1-for-10, or a dividend's cash per share."`
}

type corporateActions struct {
	Items []corporateAction `json:"items" doc:"By ex-date."`
}

func toActions(as []marketdata.CorporateAction) corporateActions {
	out := corporateActions{Items: make([]corporateAction, len(as))}
	for i, a := range as {
		out.Items[i] = corporateAction{a.ExDate, string(a.Kind), a.Value}
	}
	return out
}

// maxActionsFile caps an uploaded file of corporate actions.
const maxActionsFile = 1 << 20

func registerActions(api huma.API, s Services) {
	tags := []string{"Instruments"}
	huma.Register(api, huma.Operation{
		OperationID: "listCorporateActions", Method: http.MethodGet, Path: "/api/v1/instruments/{key}/corporate-actions",
		Summary:     "An instrument's splits and dividends",
		Description: "The corporate actions bars are adjusted for (FR-DATA-12): fetched from the source when it provides them, or imported.",
		Tags:        tags, Errors: []int{http.StatusNotFound}, Metadata: allow(member),
	}, func(ctx context.Context, in *instrumentInput) (*struct{ Body corporateActions }, error) {
		instrument, err := instrumentByKey(ctx, s, in.Key)
		if err != nil {
			return nil, err
		}
		as, err := s.Adjuster.Actions(ctx, instrument)
		if err != nil {
			s.Log.ErrorContext(ctx, "read corporate actions", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		return &struct{ Body corporateActions }{toActions(as)}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "importCorporateActions", Method: http.MethodPost, Path: "/api/v1/instruments/{key}/corporate-actions:import",
		Summary: "Import an instrument's splits and dividends",
		Description: "Replaces the instrument's corporate actions with those of a CSV with the columns ex_date, kind (split or dividend) and value. " +
			"A source that provides corporate actions replaces them again when it is next asked, twice a day. They change every user's charts, so only admins import.",
		Tags: tags, MaxBodyBytes: maxActionsFile, Errors: []int{http.StatusNotFound, http.StatusUnprocessableEntity}, Metadata: allow(admin),
	}, func(ctx context.Context, in *struct {
		Key     string `path:"key" doc:"Instrument key, such as csv:EURUSD." example:"csv:EURUSD"`
		RawBody huma.MultipartFormFiles[struct {
			File huma.FormFile `form:"file" required:"true" doc:"The CSV."`
		}]
	},
	) (*struct{ Body corporateActions }, error) {
		file := in.RawBody.Data().File
		defer func() { _ = file.Close() }()
		instrument, err := instrumentByKey(ctx, s, in.Key)
		if err != nil {
			return nil, err
		}
		as, err := marketdata.ReadActions(file)
		if err != nil {
			return nil, invalidField("body.file", err.Error(), nil)
		}
		if err := s.Adjuster.Replace(ctx, instrument, as); err != nil {
			s.Log.ErrorContext(ctx, "import corporate actions", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		s.record(ctx, audit.Entry{
			Action: audit.CorporateActionsImport, Target: "instrument:" + instrument.Key(), Outcome: audit.Success,
			Detail: map[string]string{"rows": strconv.Itoa(len(as))},
		})
		stored, err := s.Adjuster.Actions(ctx, instrument)
		if err != nil {
			s.Log.ErrorContext(ctx, "read corporate actions", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		return &struct{ Body corporateActions }{toActions(stored)}, nil
	})
}
