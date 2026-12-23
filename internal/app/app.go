// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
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
	Sources []string // the connectors to enable, by slug: fake, binance, kraken, coinbase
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
	log.Info("serving", "url", "http://"+ln.Addr().String(), "data_dir", opts.DataDir, "sources", opts.Sources)
	clk := clock.System{}
	limiters := marketdata.NewHostLimiters(clk)
	connectors := make(map[string]marketdata.Connector, len(opts.Sources))
	for _, slug := range opts.Sources {
		c, err := newConnector(slug, clk, limiters)
		if err != nil {
			return err
		}
		connectors[slug] = marketdata.Derive(c, clk)
	}

	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(opts.DataDir, "wickframe.db"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	if err := store.Migrate(ctx); err != nil {
		return err
	}
	for _, slug := range opts.Sources {
		syncCatalogue(ctx, store, slug, connectors[slug], log)
	}

	hub := bus.New[marketdata.CandleUpdate]()
	persister := marketdata.NewPersister(store, hub)
	history := marketdata.NewHistory(store, store, clk, connectors)
	backfills := bus.New[marketdata.Gap]()
	gaps := marketdata.NewGaps(store, history, hub, backfills, clk, log)
	children := []supervise.Child{{Name: "persister", Run: persister.Run}, {Name: "gaps", Run: gaps.Run}}
	statuses := bus.New[marketdata.StreamState]()
	streams := make(map[string]*marketdata.Streams, len(connectors))
	infos := make(map[string]marketdata.ConnectorInfo, len(connectors))
	for _, slug := range opts.Sources {
		streams[slug] = marketdata.NewStreams(connectors[slug], publisher{hub, gaps, log}, statuses, clk, log)
		infos[slug] = connectors[slug].Info()
		children = append(children, supervise.Child{Name: "streams " + slug, Run: streams[slug].Run})
	}
	acquire := func(in marketdata.Instrument, tf marketdata.Timeframe) func() {
		if s := streams[in.Source]; s != nil {
			return s.Acquire(in, tf)
		}
		return func() {}
	}
	indicators := cache.New(indicator.Builtins, store, history, hub, backfills, bus.New[cache.Event](), log)
	children = append(children, supervise.Child{Name: "indicators", Run: indicators.Run})
	gateway := ws.New(ws.Config{
		Hub: hub, Backfills: backfills, Statuses: statuses, Instruments: store, LastClosedT: history.LastClosedT, Acquire: acquire,
		Indicators: indicators, DayOpen: history.DayOpen, Last: history.Last, Origins: names.origins, Clock: clk,
	})

	mux := http.NewServeMux()
	httpapi.New(mux, httpapi.Services{Instruments: store, History: history, Indicators: indicators, Sources: infos, Workspace: workspace.NewService(store, clk), Log: log})
	mux.Handle("GET /api/v1/ws", gateway)
	mux.Handle("GET /", webui.Handler())

	children = append(children,
		supervise.Child{Name: "catalogue", Run: func(ctx context.Context) error {
			return refreshCatalogues(ctx, store, opts.Sources, connectors, log)
		}},
		supervise.Child{Name: "http", Run: func(ctx context.Context) error {
			return serveHTTP(ctx, ln, names.check(mux), gateway)
		}},
	)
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
