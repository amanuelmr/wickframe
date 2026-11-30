// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"maps"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"
)

type source struct {
	Slug      string `json:"slug" doc:"The source's slug, the part of an instrument key before the colon."`
	Connector string `json:"connector" doc:"The connector type, such as binance."`
	Name      string `json:"name" doc:"Display name."`
	TermsURL  string `json:"termsURL" doc:"The source's terms of use, shown wherever its data is."`
	Freshness string `json:"freshness" doc:"realtime, eod or delayed(<duration>)."`
}

type sourceList struct {
	Items []source `json:"items" doc:"Enabled sources, ordered by slug."`
}

func registerSources(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "listSources",
		Method:      http.MethodGet,
		Path:        "/api/v1/sources",
		Summary:     "List the enabled data sources",
		Tags:        []string{"Sources"},
	}, func(context.Context, *struct{}) (*struct{ Body sourceList }, error) {
		out := &struct{ Body sourceList }{sourceList{Items: []source{}}}
		for _, slug := range slices.Sorted(maps.Keys(s.Sources)) {
			info := s.Sources[slug]
			out.Body.Items = append(out.Body.Items, source{
				Slug: slug, Connector: info.ID, Name: info.Name, TermsURL: info.TermsURL, Freshness: string(info.Freshness),
			})
		}
		return out, nil
	})
}
