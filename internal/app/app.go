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
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/fake"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/supervise"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
	"github.com/amanuelmr/wickframe/internal/webui"
)

// DefaultAddr is where serve listens unless told otherwise.
const DefaultAddr = "127.0.0.1:7317"

// fakeSource is the slug of the fake connector's source, the only one for now.
const fakeSource = "fake"

const shutdownTimeout = 30 * time.Second

// Run serves the web UI and the WebSocket API on ln until ctx is done, with
// live candles from the fake connector's demo market. Closed candles are stored
// in a SQLite database in dataDir.
func Run(ctx context.Context, ln net.Listener, dataDir string, log *slog.Logger) (err error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(dataDir, "wickframe.db"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	if err := store.Migrate(ctx); err != nil {
		return err
	}

	clk := clock.System{}
	connector := fake.New(fake.Demo(), clk)
	diff, err := marketdata.SyncCatalogue(ctx, store, fakeSource, connector)
	if err != nil {
		return err
	}
	log.Info("synced the instrument catalogue", "source", fakeSource, "new", len(diff.New), "delisted", len(diff.Delisted), "changed", len(diff.Changed))
	listed, err := store.SourceInstruments(ctx, fakeSource)
	if err != nil {
		return err
	}
	ids := make(map[string]int32, len(listed))
	for _, in := range listed {
		ids[in.Symbol] = in.ID
	}
	subs := marketdata.StreamSubs(listed, marketdata.TF1m)
	series := make([]marketdata.Series, len(subs))
	for i, sub := range subs {
		series[i] = marketdata.Series{InstrumentID: ids[sub.Symbol], TF: sub.TF}
	}

	hub := bus.New[marketdata.CandleUpdate]()
	persister := marketdata.NewPersister(store, hub, series...)
	history := marketdata.NewHistory(store, store, clk, map[string]marketdata.Connector{fakeSource: connector})
	gateway := ws.New(hub, store, store.LastCandleT)

	mux := http.NewServeMux()
	httpapi.New(mux, httpapi.Services{Instruments: store, History: history, Log: log})
	mux.Handle("GET /api/v1/ws", gateway)
	mux.Handle("GET /", webui.Handler())

	return supervise.New(log, clk,
		supervise.Child{Name: "persister", Run: persister.Run},
		supervise.Child{Name: "connector", Run: func(ctx context.Context) error {
			return connector.Stream(ctx, subs, nil, publisher{hub, ids, log}) //nolint:wrapcheck // the supervisor logs it with the child's name
		}},
		supervise.Child{Name: "http", Run: func(ctx context.Context) error {
			return serveHTTP(ctx, ln, mux, gateway)
		}},
	).Run(ctx)
}

// publisher validates a connector's updates and publishes the valid ones.
type publisher struct {
	hub *bus.Hub[marketdata.CandleUpdate]
	ids map[string]int32 // instrument IDs by symbol
	log *slog.Logger
}

func (p publisher) Candle(u marketdata.CandleUpdate) {
	if err := marketdata.ValidateCandle(u); err != nil {
		p.log.Warn("dropped an invalid candle update", logx.KeyErr, err, "symbol", u.Sub.Symbol, "tf", u.Sub.TF.String(), "update", u)
		return
	}
	topic := marketdata.CandleTopic(p.ids[u.Sub.Symbol], u.Sub.TF)
	if u.Closed {
		p.hub.Publish(topic, u)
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
