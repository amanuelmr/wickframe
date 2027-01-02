// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/script"
	scriptrt "github.com/amanuelmr/wickframe/internal/script/runtime"
)

type userScript struct {
	ID         string     `json:"id" format:"uuid"`
	Title      string     `json:"title"`
	Source     string     `json:"source,omitempty" doc:"The Starlark source; only on a single script."`
	Descriptor descriptor `json:"descriptor" doc:"The script as an indicator, with the id script:<id>."`
	Disabled   string     `json:"disabled,omitempty" doc:"Why the script stopped at this version, if it has; a new version starts enabled."`
	Version    int32      `json:"version" doc:"The stored version, also sent as the ETag."`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

type scriptOutput struct {
	ETag string `header:"ETag"`
	Body userScript
}

type scriptIDInput struct {
	ID string `path:"id" format:"uuid"`
}

type scriptSource struct {
	Source string `json:"source" maxLength:"65536" doc:"The Starlark source, as a .star file holds it."`
}

type putScriptInput struct {
	ID      string `path:"id" format:"uuid"`
	IfMatch string `header:"If-Match" doc:"The ETag of the version the change was made to; required."`
	Body    scriptSource
}

func toScript(sc script.Script, withSource bool) userScript {
	out := userScript{
		ID: sc.ID.String(), Title: sc.Declaration.Title, Descriptor: newDescriptor(sc.Descriptor()), Disabled: sc.Disabled, Version: sc.Version,
		CreatedAt: time.UnixMilli(sc.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(sc.UpdatedAt).UTC(),
	}
	out.Descriptor.Disabled = sc.Disabled
	if withSource {
		out.Source = sc.Source
	}
	return out
}

// scriptError maps the script service's errors to problems; a compile error
// names its line and column.
func scriptError(ctx context.Context, s Services, err error) error {
	var ce *scriptrt.Error
	switch {
	case errors.As(err, &ce):
		return invalidField("body.source", ce.Error(), nil)
	case errors.Is(err, script.ErrNotFound):
		return huma.Error404NotFound("no such script")
	case errors.Is(err, script.ErrVersionMismatch):
		return huma.Error412PreconditionFailed("the script changed elsewhere")
	default:
		s.Log.ErrorContext(ctx, "script", logx.KeyErr, err)
		return huma.Error500InternalServerError("")
	}
}

func registerScripts(api huma.API, s Services) {
	tags := []string{"Scripts"}
	parse := func(raw string) (id.ID, error) {
		v, err := id.Parse(raw)
		if err != nil {
			return v, huma.Error404NotFound("no such script")
		}
		return v, nil
	}
	respond := func(ctx context.Context, sc script.Script, err error) (*scriptOutput, error) {
		if err != nil {
			return nil, scriptError(ctx, s, err)
		}
		return &scriptOutput{ETag: etag(sc.Version), Body: toScript(sc, true)}, nil
	}
	huma.Register(api, huma.Operation{
		OperationID: "listScripts", Method: http.MethodGet, Path: "/api/v1/scripts",
		Summary: "List your scripts", Tags: tags, Metadata: allow(member),
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Items []userScript `json:"items" doc:"Oldest first, without their source."`
		}
	}, error,
	) {
		scs, err := s.Scripts.List(ctx, owner(ctx))
		if err != nil {
			return nil, scriptError(ctx, s, err)
		}
		out := &struct {
			Body struct {
				Items []userScript `json:"items" doc:"Oldest first, without their source."`
			}
		}{}
		out.Body.Items = make([]userScript, 0, len(scs))
		for _, sc := range scs {
			out.Body.Items = append(out.Body.Items, toScript(sc, false))
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "validateScript", Method: http.MethodPost, Path: "/api/v1/scripts:validate",
		Summary: "Check a script", Description: "Compiles a script without saving it, and returns it as an indicator, as an import shows it before saving.",
		Tags: tags, Errors: []int{http.StatusUnprocessableEntity}, Metadata: allow(member),
	}, func(ctx context.Context, in *struct{ Body scriptSource }) (*struct{ Body descriptor }, error) {
		d, err := s.Scripts.Validate(ctx, owner(ctx), in.Body.Source)
		if err != nil {
			return nil, scriptError(ctx, s, err)
		}
		return &struct{ Body descriptor }{newDescriptor(d.Descriptor(script.IDPrefix, 0))}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "createScript", Method: http.MethodPost, Path: "/api/v1/scripts",
		Summary: "Add a script", Description: "Compiles and saves a script, such as an imported .star file, as yours.",
		Tags: tags, DefaultStatus: http.StatusCreated, Errors: []int{http.StatusUnprocessableEntity}, Metadata: allow(member),
	}, func(ctx context.Context, in *struct{ Body scriptSource }) (*scriptOutput, error) {
		sc, err := s.Scripts.Create(ctx, owner(ctx), in.Body.Source)
		return respond(ctx, sc, err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "getScript", Method: http.MethodGet, Path: "/api/v1/scripts/{id}",
		Summary: "A script", Tags: tags, Errors: []int{http.StatusNotFound}, Metadata: allow(member),
	}, func(ctx context.Context, in *scriptIDInput) (*scriptOutput, error) {
		sid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		sc, err := s.Scripts.Get(ctx, owner(ctx), sid)
		return respond(ctx, sc, err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "getScriptSource", Method: http.MethodGet, Path: "/api/v1/scripts/{id}/source",
		Summary: "Export a script", Description: "Downloads the script's source as a .star file, which imports back as it is.",
		Tags: tags, Errors: []int{http.StatusNotFound}, Metadata: allow(member),
		Responses: map[string]*huma.Response{"200": {Description: "The file.", Content: map[string]*huma.MediaType{"text/plain": {}}}},
	}, func(ctx context.Context, in *scriptIDInput) (*huma.StreamResponse, error) {
		sid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		sc, err := s.Scripts.Get(ctx, owner(ctx), sid)
		if err != nil {
			return nil, scriptError(ctx, s, err)
		}
		name := unsafeName.ReplaceAllString(sc.Declaration.Title, "_") + ".star"
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			hc.SetHeader("Content-Type", "text/plain; charset=utf-8")
			hc.SetHeader("Content-Disposition", `attachment; filename="`+name+`"`)
			_, _ = hc.BodyWriter().Write([]byte(sc.Source))
		}}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "updateScript", Method: http.MethodPut, Path: "/api/v1/scripts/{id}",
		Summary: "Change a script", Description: "Replaces the source; the new version starts enabled.", Tags: tags,
		Errors:   []int{http.StatusNotFound, http.StatusPreconditionFailed, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Metadata: allow(member),
	}, func(ctx context.Context, in *putScriptInput) (*scriptOutput, error) {
		expected, err := ifMatchVersion(in.IfMatch)
		if err != nil {
			return nil, err
		}
		sid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		sc, err := s.Scripts.Update(ctx, owner(ctx), sid, expected, in.Body.Source)
		return respond(ctx, sc, err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "deleteScript", Method: http.MethodDelete, Path: "/api/v1/scripts/{id}",
		Summary: "Delete a script", Tags: tags, DefaultStatus: http.StatusNoContent, Errors: []int{http.StatusNotFound}, Metadata: allow(member),
	}, func(ctx context.Context, in *scriptIDInput) (*struct{}, error) {
		sid, err := parse(in.ID)
		if err != nil {
			return nil, err
		}
		if err := s.Scripts.Delete(ctx, owner(ctx), sid); err != nil {
			return nil, scriptError(ctx, s, err)
		}
		return &struct{}{}, nil
	})
}
