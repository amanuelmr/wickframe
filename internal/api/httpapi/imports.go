// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/csvimport"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

type importForm struct {
	File       huma.FormFile `form:"file" required:"true" doc:"A CSV, or a ZIP holding one."`
	Instrument string        `form:"instrument" required:"true" doc:"The instrument key; one of the csv source is made if missing, such as csv:EURUSD." example:"csv:EURUSD"`
	TF         string        `form:"tf" required:"true" doc:"The timeframe of the file's bars: 1m, 3m, 5m, 15m, 30m, 1h, 2h, 4h, 6h, 12h, 1D, 1W or 1M."`
	Layout     string        `form:"layout" required:"true" doc:"The file's layout: wickframe, binance or kraken."`
}

type badRow struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

type importReport struct {
	Rows     int      `json:"rows" doc:"The good bars."`
	BadRows  int      `json:"badRows" doc:"The lines with no good bar."`
	Bad      []badRow `json:"bad" doc:"The first 100 bad lines."`
	First    []bar    `json:"first" doc:"The first 10 good bars, for a preview."`
	From     *int64   `json:"from,omitempty" doc:"The open time of the first good bar, Unix ms."`
	To       *int64   `json:"to,omitempty" doc:"The open time of the last good bar, Unix ms."`
	Imported int      `json:"imported" doc:"Bars written."`
}

type candleImport struct {
	ID         string       `json:"id" format:"uuid"`
	Instrument string       `json:"instrument"`
	TF         string       `json:"tf"`
	Layout     string       `json:"layout"`
	Status     string       `json:"status" enum:"checked,queued,running,done,failed" doc:"checked until started; failed when the file has bad rows that are not skipped, or the store failed."`
	SkipBad    bool         `json:"skipBad"`
	Written    int          `json:"written" doc:"Bars written so far, of report.rows."`
	Error      string       `json:"error,omitempty"`
	Report     importReport `json:"report"`
	UpdatedAt  time.Time    `json:"updatedAt"`
}

type importOutputBody struct{ Body candleImport }

type importIDInput struct {
	ID string `path:"id" format:"uuid"`
}

type startImportInput struct {
	ID   string `path:"id" format:"uuid"`
	Body struct {
		SkipBad bool `json:"skipBad,omitempty" doc:"Import the good rows of a file with bad ones."`
	}
}

func toImport(j marketdata.ImportJob) candleImport {
	r := j.Report
	out := candleImport{
		ID: j.ID.String(), Instrument: j.Request.Instrument, TF: j.Request.TF.String(), Layout: string(j.Request.Layout), Status: string(j.Status),
		SkipBad: j.Request.SkipBad, Written: j.Written, Error: j.Err, UpdatedAt: j.At.UTC(),
		Report: importReport{Rows: r.Rows, BadRows: r.BadRows, Bad: make([]badRow, len(r.Bad)), First: make([]bar, len(r.First)), Imported: r.Imported},
	}
	for i, b := range r.Bad {
		out.Report.Bad[i] = badRow{Line: b.Line, Reason: b.Reason}
	}
	for i, c := range r.First {
		out.Report.First[i] = bar{T: c.T, O: c.O, H: c.H, L: c.L, C: c.C, V: c.V}
	}
	if r.Rows > 0 {
		out.Report.From, out.Report.To = &r.From, &r.To
	}
	return out
}

// importError maps the import queue's errors to problems.
func importError(err error) error {
	switch {
	case errors.Is(err, marketdata.ErrNotFound):
		return huma.Error404NotFound("no such import")
	case errors.Is(err, marketdata.ErrImportStarted):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, marketdata.ErrBadFile):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return err
}

func registerImports(api huma.API, s Services) {
	tags := []string{"Candle imports"}
	parse := func(raw string) (id.ID, error) {
		v, err := id.Parse(raw)
		if err != nil {
			return id.ID{}, huma.Error404NotFound("no such import")
		}
		return v, nil
	}
	huma.Register(api, huma.Operation{
		OperationID: "checkCandleImport", Method: http.MethodPost, Path: "/api/v1/candle-imports",
		Summary: "Upload a file of candles and check it",
		Description: "Keeps the file and reports its good and bad rows, with the first bars, importing nothing until started. " +
			"Imports change instruments every user sees, so only admins import; in server mode a file is at most server.maxImportMB.",
		Tags: tags, DefaultStatus: http.StatusCreated, MaxBodyBytes: s.MaxImportBytes, BodyReadTimeout: -1,
		Errors: []int{http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity}, Metadata: allow(admin),
	}, func(ctx context.Context, in *struct {
		RawBody huma.MultipartFormFiles[importForm]
	},
	) (*importOutputBody, error) {
		form := in.RawBody.Data()
		defer func() { _ = form.File.Close() }()
		tf, ok := marketdata.ParseTimeframe(form.TF)
		if !ok {
			return nil, invalidField("body.tf", "is not a timeframe", form.TF)
		}
		if !slices.Contains(csvimport.Layouts, csvimport.Layout(form.Layout)) {
			return nil, invalidField("body.layout", "is not wickframe, binance or kraken", form.Layout)
		}
		j, err := s.Imports.Check(ctx, owner(ctx), form.File, marketdata.ImportRequest{Instrument: form.Instrument, TF: tf, Layout: csvimport.Layout(form.Layout)})
		if err != nil {
			return nil, importError(err)
		}
		return &importOutputBody{toImport(j)}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "startCandleImport", Method: http.MethodPost, Path: "/api/v1/candle-imports/{id}:start",
		Summary: "Import a checked file", Description: "Queues the import; imports run one at a time. Starting a file with bad rows is a 422 unless skipBad is set.",
		Tags: tags, DefaultStatus: http.StatusAccepted, Errors: []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity}, Metadata: allow(admin),
	}, func(ctx context.Context, in *startImportInput) (*importOutputBody, error) {
		jid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		j, err := s.Imports.Start(owner(ctx), jid, in.Body.SkipBad)
		if err != nil {
			return nil, importError(err)
		}
		s.record(ctx, audit.Entry{
			Action: audit.CandleImport, Target: "instrument:" + j.Request.Instrument, Outcome: audit.Success,
			Detail: map[string]string{"tf": j.Request.TF.String(), "layout": string(j.Request.Layout), "rows": strconv.Itoa(j.Report.Rows)},
		})
		return &importOutputBody{toImport(j)}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "getCandleImport", Method: http.MethodGet, Path: "/api/v1/candle-imports/{id}",
		Summary: "An import", Description: "Its status and progress; kept for an hour after its last change.",
		Tags: tags, Errors: []int{http.StatusNotFound}, Metadata: allow(admin),
	}, func(ctx context.Context, in *importIDInput) (*importOutputBody, error) {
		jid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		j, err := s.Imports.Job(owner(ctx), jid)
		if err != nil {
			return nil, importError(err)
		}
		return &importOutputBody{toImport(j)}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "deleteCandleImport", Method: http.MethodDelete, Path: "/api/v1/candle-imports/{id}",
		Summary: "Drop an import", Description: "Drops a checked or finished import and its file; one queued or running is a 409.",
		Tags: tags, DefaultStatus: http.StatusNoContent, Errors: []int{http.StatusNotFound, http.StatusConflict}, Metadata: allow(admin),
	}, func(ctx context.Context, in *importIDInput) (*struct{}, error) {
		jid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		if err := s.Imports.Delete(owner(ctx), jid); err != nil {
			return nil, importError(err)
		}
		return &struct{}{}, nil
	})
}
