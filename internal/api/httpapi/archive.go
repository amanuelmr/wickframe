// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// archiveFormat names the export archive's format.
const archiveFormat = "wickframe-export"

// maxImport is the largest archive an import takes (11-security §6).
const maxImport = 100 << 20

type archivedDrawing struct {
	Instrument string       `json:"instrument" doc:"Instrument key, such as binance:BTCUSDT."`
	Tool       string       `json:"tool" enum:"trend_line,ray,horizontal_line,vertical_line,rectangle,fib_retracement,text"`
	Anchors    []anchor     `json:"anchors" minItems:"1" maxItems:"2"`
	Style      drawingStyle `json:"style"`
	Text       string       `json:"text,omitempty" maxLength:"500"`
	V          int32        `json:"v"`
	Z          int32        `json:"z"`
	Locked     bool         `json:"locked"`
	Hidden     bool         `json:"hidden"`
}

type archivedLayout struct {
	Name     string            `json:"name" minLength:"1" maxLength:"80"`
	Default  bool              `json:"default" doc:"Whether it opened on start where it was exported; an import keeps the importer's default."`
	Doc      layoutDoc         `json:"doc"`
	Drawings []archivedDrawing `json:"drawings" doc:"On every instrument."`
}

type archivedWatchlist struct {
	Name     string             `json:"name" minLength:"1" maxLength:"80"`
	Sections []watchlistSection `json:"sections"`
}

type archive struct {
	Format     string              `json:"format" enum:"wickframe-export"`
	Version    int32               `json:"version" minimum:"1" doc:"The archive format's version; an import refuses a newer one than the server's."`
	ExportedAt time.Time           `json:"exportedAt" required:"false" doc:"When it was exported; an import ignores it."`
	Layouts    []archivedLayout    `json:"layouts"`
	Watchlists []archivedWatchlist `json:"watchlists"`
	Alerts     []map[string]any    `json:"alerts" maxItems:"0" doc:"Empty until alerts exist."`
	Settings   map[string]any      `json:"settings" maxProperties:"0" doc:"Empty until settings exist."`
}

type exportOutput struct {
	ContentDisposition string `header:"Content-Disposition"`
	Body               archive
}

type importOutput struct {
	Body struct {
		Layouts    int `json:"layouts" doc:"How many layouts were added."`
		Watchlists int `json:"watchlists" doc:"How many watchlists were added."`
	}
}

func registerArchive(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "exportData",
		Method:      http.MethodGet,
		Path:        "/api/v1/export",
		Summary:     "Export your data",
		Description: "Returns the caller's layouts with their drawings, and watchlists, as a versioned JSON archive that import takes back, into any account.",
		Tags:        []string{"Archive"},
		Metadata:    allow(member),
	}, func(ctx context.Context, _ *struct{}) (*exportOutput, error) {
		a, err := s.Workspace.Export(ctx, owner(ctx))
		if err != nil {
			s.Log.ErrorContext(ctx, "export", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := &exportOutput{ContentDisposition: `attachment; filename="wickframe-export.json"`}
		out.Body = archive{
			Format: archiveFormat, Version: workspace.ArchiveVersion, ExportedAt: s.Clock.Now().UTC().Truncate(time.Second),
			Layouts: make([]archivedLayout, len(a.Layouts)), Watchlists: make([]archivedWatchlist, len(a.Watchlists)),
			Alerts: []map[string]any{}, Settings: map[string]any{},
		}
		for i, l := range a.Layouts {
			al := archivedLayout{Name: l.Name, Default: l.Default, Drawings: make([]archivedDrawing, len(l.Drawings))}
			if err := json.Unmarshal(l.Doc, &al.Doc); err != nil {
				s.Log.ErrorContext(ctx, "export", logx.KeyErr, err)
				return nil, huma.Error500InternalServerError("")
			}
			for j, d := range toDrawings(l.Drawings) {
				al.Drawings[j] = archivedDrawing{
					Instrument: l.Drawings[j].Instrument, Tool: d.Tool, Anchors: d.Anchors, Style: d.Style, Text: d.Text,
					V: d.V, Z: d.Z, Locked: d.Locked, Hidden: d.Hidden,
				}
			}
			out.Body.Layouts[i] = al
		}
		for i, w := range a.Watchlists {
			out.Body.Watchlists[i] = archivedWatchlist{Name: w.Name, Sections: toWatchlist(w).Sections}
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "importData",
		Method:      http.MethodPost,
		Path:        "/api/v1/import",
		Summary:     "Import an archive",
		Description: "Adds an export archive's layouts, with their drawings, and watchlists to the caller's, with new IDs; " +
			"a name already used gets \" (2)\" and so on, and the caller's default layout stays. Everything is checked before anything is added.",
		Tags:         []string{"Archive"},
		MaxBodyBytes: maxImport,
		Errors:       []int{http.StatusUnprocessableEntity},
		Metadata:     allow(member),
	}, func(ctx context.Context, in *struct{ Body archive }) (*importOutput, error) {
		if in.Body.Version > workspace.ArchiveVersion {
			return nil, invalidField("body.version", "is newer than this server takes; upgrade Wickframe to import it", in.Body.Version)
		}
		var a workspace.Archive
		for _, al := range in.Body.Layouts {
			doc, err := json.Marshal(al.Doc)
			if err != nil {
				return nil, err //nolint:wrapcheck // a typed document marshals
			}
			l := workspace.ArchivedLayout{Layout: workspace.Layout{Name: al.Name, Doc: doc}}
			for _, d := range al.Drawings {
				wd := fromDrawing(id.ID{}, drawing{Tool: d.Tool, Anchors: d.Anchors, Style: d.Style, Text: d.Text, V: d.V, Z: d.Z, Locked: d.Locked, Hidden: d.Hidden})
				wd.Instrument = d.Instrument
				l.Drawings = append(l.Drawings, wd)
			}
			a.Layouts = append(a.Layouts, l)
		}
		for _, w := range in.Body.Watchlists {
			a.Watchlists = append(a.Watchlists, workspace.Watchlist{Name: w.Name, Sections: fromSections(w.Sections)})
		}
		layouts, watchlists, err := s.Workspace.Import(ctx, owner(ctx), a)
		var invalid *workspace.ValidationError
		switch {
		case errors.As(err, &invalid):
			return nil, invalidField(invalid.Field, invalid.Message, nil)
		case err != nil:
			s.Log.ErrorContext(ctx, "import", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := &importOutput{}
		out.Body.Layouts, out.Body.Watchlists = layouts, watchlists
		return out, nil
	})
}
