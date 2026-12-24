// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/amanuelmr/wickframe/internal/api/httpapi"
	"github.com/amanuelmr/wickframe/internal/api/ws"
	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
	"github.com/amanuelmr/wickframe/internal/platform/supervise"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
	"github.com/amanuelmr/wickframe/internal/webui"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// DefaultAddr is where serve listens unless told otherwise.
const DefaultAddr = "127.0.0.1:7317"

const shutdownTimeout = 30 * time.Second

// Options configure Run.
type Options struct {
	DataDir string
	// Sources are the connectors of the sources stored on the first start,
	// and SourcesGiven whether they were given rather than the default.
	Sources      []string
	SourcesGiven bool
	// SecretKey is the master key in base64, or SecretKeyFile a file holding
	// it; with neither, one is generated in the data directory.
	SecretKey, SecretKeyFile string
	// PublicURL is where browsers reach the server, such as
	// "https://charts.example.com"; empty for personal mode on loopback.
	PublicURL string
}

// Run serves the web UI and the APIs on ln until ctx is done, with market
// data from the enabled sources. Closed candles of streamed series are stored
// in a SQLite database in the data directory.
func Run(ctx context.Context, ln net.Listener, opts Options, log *slog.Logger) (err error) {
	names, err := newSite(opts.PublicURL, ln.Addr())
	if err != nil {
		return err
	}
	log.Info("serving", "url", "http://"+ln.Addr().String(), "data_dir", opts.DataDir)
	clk := clock.System{}
	limiters := marketdata.NewHostLimiters(clk)

	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	keyFile := filepath.Join(opts.DataDir, "secret.key")
	key, created, err := secret.LoadKey(secret.Personal, opts.SecretKey, opts.SecretKeyFile, keyFile)
	if err != nil {
		return err
	}
	if f := cmp.Or(opts.SecretKeyFile, keyFile); opts.SecretKey == "" && secret.Exposed(f) {
		log.Warn("other users can read the secret key file: make it readable by its owner only", "file", f)
	}
	if created {
		log.Warn("generated the secret key that encrypts data source credentials: back it up, as they cannot be read without it", "file", keyFile)
	}
	keys, err := secret.NewKeyring(key)
	if err != nil {
		return err
	}
	store, err := sqlite.Open(ctx, filepath.Join(opts.DataDir, "wickframe.db"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	if err := store.Migrate(ctx); err != nil {
		return err
	}

	hub := bus.New[marketdata.CandleUpdate]()
	persister := marketdata.NewPersister(store, hub)
	statuses := bus.New[marketdata.StreamState]()
	pub := &publisher{hub: hub, log: log}
	var service *marketdata.SourceService
	build := func(s marketdata.Source) (marketdata.Connector, error) { return service.Build(s) }
	sources := marketdata.NewRegistry(ctx, build, store, pub, statuses, clk, log)
	service = marketdata.NewSourceService(store, keys, connectorTypes(clk, limiters), sources, clk, log)
	history := marketdata.NewHistory(store, store, clk, sources)
	backfills := bus.New[marketdata.Gap]()
	gaps := marketdata.NewGaps(store, history, hub, backfills, clk, log)
	pub.gaps = gaps
	if err := service.Start(ctx, opts.Sources, opts.SourcesGiven); err != nil {
		return err
	}
	indicators := cache.New(indicator.Builtins, store, history, hub, backfills, bus.New[cache.Event](), log)
	gateway := ws.New(ws.Config{
		Hub: hub, Backfills: backfills, Statuses: statuses, Instruments: store, LastClosedT: history.LastClosedT, Acquire: sources.Acquire,
		Indicators: indicators, DayOpen: history.DayOpen, Last: history.Last, Origins: names.origins, Clock: clk,
	})

	mux := http.NewServeMux()
	httpapi.New(mux, httpapi.Services{Instruments: store, History: history, Indicators: indicators, Sources: service, Workspace: workspace.NewService(store, clk), Log: log})
	mux.Handle("GET /api/v1/ws", gateway)
	mux.Handle("GET /", webui.Handler())

	children := []supervise.Child{
		{Name: "persister", Run: persister.Run},
		{Name: "gaps", Run: gaps.Run},
		{Name: "sources", Run: sources.Run},
		{Name: "indicators", Run: indicators.Run},
		{Name: "catalogue", Run: func(ctx context.Context) error {
			return refreshCatalogues(ctx, store, sources, log)
		}},
		{Name: "http", Run: func(ctx context.Context) error {
			return serveHTTP(ctx, ln, names.check(mux), gateway)
		}},
	}
	// Children stop in reverse: the API first, the persister last.
	return supervise.New(log, clk, children...).Run(ctx)
}

// publisher validates the updates of streamed series, which carry their
// InstrumentID, publishes the valid ones and reports resumed series to gaps.
type publisher struct {
	hub  *bus.Hub[marketdata.CandleUpdate]
	gaps *marketdata.Gaps
	log  *slog.Logger
}

func (p publisher) Candle(u marketdata.CandleUpdate) {
	if err := marketdata.ValidateCandle(u); err != nil {
		p.log.Warn("dropped an invalid candle update", logx.KeyErr, err, "symbol", u.Sub.Symbol, "tf", u.Sub.TF.String(), "update", u)
		return
	}
	if u.Resumed {
		p.gaps.Resumed(marketdata.Series{InstrumentID: u.InstrumentID, TF: u.Sub.TF}, u.After, u.T)
	}
	topic := marketdata.CandleTopic(u.InstrumentID, u.Sub.TF)
	if u.Closed {
		p.hub.Publish(topic, u)
		p.hub.Publish(marketdata.ClosedTopic, u)
	} else {
		p.hub.PublishConflatable(topic, u)
	}
}

func serveHTTP(ctx context.Context, ln net.Listener, h http.Handler, gateway *ws.Gateway) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return fmt.Errorf("serve http: %w", err)
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	err := srv.Shutdown(sctx)
	gateway.Wait()
	if err != nil {
		return fmt.Errorf("shut down http: %w", err)
	}
	return nil
}

// OpenAPI returns the HTTP API's OpenAPI document as YAML.
func OpenAPI() ([]byte, error) {
	doc, err := httpapi.New(http.NewServeMux(), httpapi.Services{}).OpenAPI().YAML()
	if err != nil {
		return nil, fmt.Errorf("openapi: %w", err)
	}
	return doc, nil
}
