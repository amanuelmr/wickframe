// SPDX-License-Identifier: AGPL-3.0-only

// Package httpapi exposes the HTTP API as huma operations, with authentication, authorisation and Problem Details errors.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"

	"github.com/alexedwards/scs/v2"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/script"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// Services are what the API's operations use. The zero value is enough to
// generate the OpenAPI document.
type Services struct {
	Instruments marketdata.InstrumentRepository
	History     *marketdata.History
	Indicators  *cache.Cache
	Sources     *marketdata.SourceService
	Workspace   *workspace.Service
	Alerts      *alert.Service
	// Reconciler puts right alerts a failed Redraw left on old drawings.
	Reconciler *alert.Reconciler
	Channels   *notify.ChannelService
	Scripts    *script.Service
	Identity   *identity.Service
	Audit      *audit.Service
	Imports    *marketdata.ImportQueue
	// MaxImportBytes caps an uploaded candle file; -1 takes any size.
	MaxImportBytes int64
	Exports        marketdata.CandleExportRepository
	Adjuster       *marketdata.Adjuster
	// MaxExportBars caps the bars of one export.
	MaxExportBars int
	// Sessions are server mode's; nil in personal mode, which has no accounts.
	Sessions *scs.SessionManager
	// SignInsChanged is called after each successful sign-in, sign-out, or
	// change to a user's password, role, factors or tokens; nil is allowed.
	SignInsChanged func()
	// OIDC is the single sign-on issuer; nil turns single sign-on off.
	OIDC *OIDC
	// Passkeys is the WebAuthn relying party; nil turns passkeys off.
	Passkeys *webauthn.WebAuthn
	// TrustedProxies are the reverse proxies whose X-Forwarded-For names the
	// client a sign-in is limited for.
	TrustedProxies []netip.Prefix
	Clock          clock.Clock
	Log            *slog.Logger
}

// API is the registered API.
type API struct {
	huma.API
	ops []*huma.Operation
}

// DocumentOperation keeps every operation, and documents those not hidden.
func (a *API) DocumentOperation(op *huma.Operation) {
	a.ops = append(a.ops, op)
	if !op.Hidden {
		a.OpenAPI().AddOperation(op)
	}
}

// Operations returns every operation in the order registered, the hidden ones,
// which the OpenAPI document leaves out, included.
func (a *API) Operations() []*huma.Operation { return a.ops }

// New registers the API's operations on mux and returns the API, whose
// OpenAPI document is also served at /api/v1/openapi.json.
func New(mux *http.ServeMux, s Services) *API {
	config := huma.DefaultConfig("Wickframe API", "1")
	config.OpenAPIPath = "/api/v1/openapi"
	config.DocsPath = ""
	config.SchemasPath = ""
	// The default hook adds a $schema field to every response body.
	config.CreateHooks = nil
	api := &API{API: humago.New(verbMux{mux, map[string]map[string]func(http.ResponseWriter, *http.Request){}}, config)}
	api.UseMiddleware(s.authorize(api))
	registerAuth(api, s)
	registerTokens(api, s)
	registerAudit(api, s)
	registerArchive(api, s)
	registerAlerts(api, s)
	registerChannels(api, s)
	registerScripts(api, s)
	registerCandles(api, s)
	registerExports(api, s)
	registerActions(api, s)
	registerImports(api, s)
	registerDrawings(api, s)
	registerIndicators(api, s)
	registerLayouts(api, s)
	registerInstruments(api, s)
	registerSources(api, s)
	registerWatchlists(api, s)
	registerShares(api, s)
	// Under /api/, a path no operation matches is a problem, not the web app the mux serves at /.
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(huma.Error404NotFound("no operation at " + r.URL.Path))
	})
	return api
}

// Problem is an RFC 9457 Problem Details error response.
type Problem struct {
	Type   string              `json:"type" doc:"Stable identifier of the problem; clients branch on it, never on title or detail." enum:"about:blank,urn:wickframe:problem:bad-request,urn:wickframe:problem:unauthorized,urn:wickframe:problem:forbidden,urn:wickframe:problem:not-found,urn:wickframe:problem:conflict,urn:wickframe:problem:validation-error,urn:wickframe:problem:too-many-requests,urn:wickframe:problem:internal-error,urn:wickframe:problem:source-error"`
	Title  string              `json:"title"`
	Status int                 `json:"status"`
	Detail string              `json:"detail,omitempty"`
	Errors []*huma.ErrorDetail `json:"errors,omitempty"`
}

func (p *Problem) Error() string { return p.Detail }

// GetStatus returns the HTTP status code.
func (p *Problem) GetStatus() int { return p.Status }

// ContentType returns the media type of problem responses.
func (p *Problem) ContentType(_ string) string { return "application/problem+json" }

var problemTypes = map[int]string{
	http.StatusBadRequest:          "urn:wickframe:problem:bad-request",
	http.StatusUnauthorized:        "urn:wickframe:problem:unauthorized",
	http.StatusForbidden:           "urn:wickframe:problem:forbidden",
	http.StatusTooManyRequests:     "urn:wickframe:problem:too-many-requests",
	http.StatusNotFound:            "urn:wickframe:problem:not-found",
	http.StatusConflict:            "urn:wickframe:problem:conflict",
	http.StatusUnprocessableEntity: "urn:wickframe:problem:validation-error",
	http.StatusInternalServerError: "urn:wickframe:problem:internal-error",
	http.StatusBadGateway:          "urn:wickframe:problem:source-error",
	http.StatusGatewayTimeout:      "urn:wickframe:problem:source-error",
}

// verbMux routes custom methods, paths ending in {param}:verb as in
// POST /api/v1/sources/{id}:test, which ServeMux patterns cannot express: the
// pattern without the verb serves each of its verbs, by the segment's end.
type verbMux struct {
	*http.ServeMux
	verbs map[string]map[string]func(http.ResponseWriter, *http.Request) // by pattern without the verb
}

func (m verbMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	i := strings.LastIndex(pattern, "}:")
	if i < 0 {
		m.ServeMux.HandleFunc(pattern, h)
		return
	}
	base, verb := pattern[:i+1], pattern[i+1:]
	if verbs, ok := m.verbs[base]; ok {
		verbs[verb] = h
		return
	}
	verbs := map[string]func(http.ResponseWriter, *http.Request){verb: h}
	m.verbs[base] = verbs
	param := base[strings.LastIndex(base, "{")+1 : len(base)-1]
	m.ServeMux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		for verb, h := range verbs {
			if v, ok := strings.CutSuffix(r.PathValue(param), verb); ok {
				r.SetPathValue(param, v)
				h(w, r)
				return
			}
		}
		http.NotFound(w, r)
	})
}

func init() {
	huma.DefaultArrayNullable = false
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		p := &Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Detail: msg}
		if t, ok := problemTypes[status]; ok {
			p.Type = t
		}
		if status == http.StatusInternalServerError {
			// Never leak internals; the handler logs the cause.
			p.Detail = ""
		}
		for _, err := range errs {
			if d, ok := err.(huma.ErrorDetailer); ok {
				p.Errors = append(p.Errors, d.ErrorDetail())
			} else if err != nil && status < http.StatusInternalServerError {
				p.Errors = append(p.Errors, &huma.ErrorDetail{Message: err.Error()})
			}
		}
		return p
	}
}

// instrumentByKey returns the instrument with a key, or a problem: 404 for an
// unknown key and 500 for a store failure.
func instrumentByKey(ctx context.Context, s Services, key string) (marketdata.Instrument, error) {
	source, symbol, ok := marketdata.ParseInstrumentKey(key)
	if !ok {
		return marketdata.Instrument{}, huma.Error404NotFound("unknown instrument " + key)
	}
	in, err := s.Instruments.Instrument(ctx, source, symbol)
	if errors.Is(err, marketdata.ErrNotFound) {
		return marketdata.Instrument{}, huma.Error404NotFound("unknown instrument " + key)
	}
	if err != nil {
		s.Log.ErrorContext(ctx, "read instrument", logx.KeyErr, err)
		return marketdata.Instrument{}, huma.Error500InternalServerError("")
	}
	return in, nil
}
