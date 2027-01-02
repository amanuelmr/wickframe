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
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/api/httpapi"
	"github.com/amanuelmr/wickframe/internal/api/ws"
	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/notify/channel"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/password"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
	"github.com/amanuelmr/wickframe/internal/platform/supervise"
	"github.com/amanuelmr/wickframe/internal/script"
	"github.com/amanuelmr/wickframe/internal/store/postgres"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
	"github.com/amanuelmr/wickframe/internal/webui"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// NFR-REL-04 allows 30 s to shut down: /readyz answers 503 for
// server.shutdownDelay, requests drain for the rest of drainTimeout, then the
// components, the persister last, have stopTimeout of their own.
var drainTimeout, stopTimeout = 25 * time.Second, 5 * time.Second

// Options configure Run.
type Options struct {
	config.Config
	// SourcesGiven is whether Sources were given rather than the default.
	SourcesGiven bool
	Version      string
	// Wrap, if set, wraps every route but the probes and metrics, as the
	// desktop app admits only its own window.
	Wrap func(http.Handler) http.Handler
}

// Run serves the web UI and the APIs on ln until ctx is done, with market
// data from the enabled sources. Closed candles of streamed series are stored
// in the configured database.
func Run(ctx context.Context, ln net.Listener, opts Options, log *slog.Logger) (err error) {
	if opts.Mode != config.ModeServer {
		if err := loopback("server.listen", ln.Addr()); err != nil {
			return err
		}
	}
	names, err := newSite(opts.Server.PublicURL, ln.Addr())
	if err != nil {
		return err
	}
	clk := clock.System{}
	metrics := newMetrics(opts.Version)
	// Serve the probes and metrics from the start, and the rest once it is built.
	h := newHealth()
	var handler atomic.Pointer[http.Handler]
	root := http.NewServeMux()
	root.HandleFunc("GET /livez", h.live)
	root.HandleFunc("GET /readyz", h.ready)
	served := make(chan error, 2)
	scrape := http.NewServeMux()
	scrape.Handle("GET /metrics", promhttp.HandlerFor(metrics, promhttp.HandlerOpts{}))
	if opts.Server.Admin.Listen == "" {
		root.Handle("GET /metrics", scrape)
	} else {
		aln, err := new(net.ListenConfig).Listen(ctx, "tcp", opts.Server.Admin.Listen)
		if err != nil {
			return fmt.Errorf("listen on server.admin.listen %s: %w", opts.Server.Admin.Listen, err)
		}
		admin := &http.Server{Handler: scrape, ReadHeaderTimeout: 10 * time.Second}
		go func() { served <- admin.Serve(aln) }()
		defer func() { _ = admin.Close() }()
	}
	var site http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if next := handler.Load(); next != nil {
			(*next).ServeHTTP(w, r)
			return
		}
		reply(w, http.StatusServiceUnavailable, "starting")
	})
	if opts.Wrap != nil {
		site = opts.Wrap(site)
	}
	root.Handle("/", names.check(site))
	// Requests, WebSockets included, end when shutdown begins, after
	// server.shutdownDelay.
	reqCtx, endRequests := context.WithCancelCause(context.WithoutCancel(ctx))
	defer endRequests(ws.ErrShutdown)
	srv := &http.Server{
		Handler:           instrument(metrics, clk, securityHeaders(root)),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return reqCtx },
	}
	go func() { served <- srv.Serve(ln) }()
	defer func() { _ = srv.Close() }() // when it fails to start; a no-op after shutdown
	log.Info("serving", "url", "http://"+ln.Addr().String(), "data_dir", opts.DataDir)
	limiters := marketdata.NewHostLimiters(clk)

	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	keyFile := filepath.Join(opts.DataDir, "secret.key")
	mode := secret.Personal
	if opts.Mode == config.ModeServer {
		mode = secret.Server
	}
	key, created, err := secret.LoadKey(mode, opts.Security.SecretKey, opts.Security.SecretKeyFile, keyFile)
	if err != nil {
		return err
	}
	if f := cmp.Or(opts.Security.SecretKeyFile, keyFile); opts.Security.SecretKey == "" && secret.Exposed(f) {
		log.Warn("other users can read the secret key file: make it readable by its owner only", "file", f)
	}
	if created {
		log.Warn("generated the secret key that encrypts data source credentials: back it up, as they cannot be read without it", "file", keyFile)
	}
	keys, err := secret.NewKeyring(key)
	if err != nil {
		return err
	}
	store, sessionStore, closeStore, err := openDatabase(ctx, opts.Config, clk)
	if err != nil {
		return err
	}
	store.CountErrors(promauto.With(metrics).NewCounter(prometheus.CounterOpts{
		Name: "wickframe_db_errors_total", Help: "Database statements that failed, other than those cancelled.",
	}).Inc)
	componentsRunning := false
	defer func() {
		// Closing it under a running persister would lose what it holds.
		if !componentsRunning {
			err = errors.Join(err, closeStore())
		}
	}()
	if err := migrate(ctx, store, opts.Database.Migrate); err != nil {
		return err
	}

	hub := bus.New[marketdata.CandleUpdate]()
	persister := marketdata.NewPersister(store, hub)
	statuses := bus.New[marketdata.StreamState]()
	pub := &publisher{hub: hub, log: log}
	var service *marketdata.SourceService
	build := func(s marketdata.Source) (marketdata.Connector, error) { return service.Build(s) }
	sources := marketdata.NewRegistry(ctx, build, store, pub, statuses, clk, log)
	registerSourceMetrics(metrics, sources)
	registerOutboxMetrics(metrics, store.Backlog)
	service = marketdata.NewSourceService(store, keys, connectorTypes(clk, limiters), sources, clk, log)
	adjuster := marketdata.NewAdjuster(store, store, sources, clk, log)
	history := marketdata.NewHistory(store, store, clk, sources, marketdata.WithAdjuster(adjuster))
	backfills := bus.New[marketdata.Gap]()
	gaps := marketdata.NewGaps(store, history, hub, backfills, clk, log)
	pub.gaps = gaps
	if err := service.Start(ctx, opts.Sources, opts.SourcesGiven); err != nil {
		return err
	}
	pool, err := newPool(ctx, opts.Scripts, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	scripts := script.NewService(store, pool, clk, log)
	indicators := cache.New(&catalog{scripts: scripts, pool: pool, log: log, newest: map[id.ID]script.Script{}}, store, history, hub, backfills, bus.New[cache.Event](), log)
	workspaces := workspace.NewService(store, clk)
	layoutChanges := bus.New[workspace.Event]()
	workspaces.OnChange(func(e workspace.Event) { layoutChanges.Publish(workspace.Topic(e.Kind, e.Resource), e) })
	drawings := httpapi.DrawingShapes{Workspace: workspaces}
	var reconciler *alert.Reconciler
	engine := alert.NewEngine(alert.EngineConfig{
		Repo: store, Market: alertMarket{store, sources}, Indicators: alertIndicators{indicators}, Candles: hub, Gaps: backfills,
		Metrics: newAlertMetrics(metrics), Clock: clk, Log: log,
		Drawings: drawings, Stale: func(owner id.ID) { reconciler.Owner(owner) },
	})
	alerts := alert.NewService(store, clk, engine.Changed)
	reconciler = alert.NewReconciler(alerts, drawings, log)
	gateway := ws.New(ws.Config{
		Hub: hub, Backfills: backfills, Statuses: statuses, Instruments: store, LastClosedT: history.LastClosedT, Acquire: sources.Acquire,
		Indicators: indicators, DayOpen: history.DayOpen, Last: history.Last, Origins: names.origins, Clock: clk, Metrics: metrics,
		Layouts: layoutChanges, MaySee: func(ctx context.Context, layout id.ID) (bool, error) {
			_, err := workspaces.AccessOf(ctx, workspace.KindLayout, layout, httpapi.User(ctx))
			if errors.Is(err, workspace.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		},
		SignedIn: httpapi.SignedIn,
	})

	ids, err := identity.NewService(store, clk, password.DefaultParams, keys)
	if err != nil {
		return err
	}
	notifiers := channel.Notifiers(newTransport(opts.Config, clk))
	channels := notify.NewChannelService(store, keys, notifiers, clk, log)
	dispatcher := notify.NewDispatcher(store, alertMessages{store, names.origins[0] + "/alerts"}, channels, notifiers, newNotifyMetrics(metrics), clk, log)
	imports := marketdata.NewImportQueue(marketdata.NewImporter(store, store, clk), clk, log)
	maxExportBars, _ := strconv.Atoi(opts.Server.MaxExportBars) // config validated it
	services := httpapi.Services{
		Instruments: store, History: history, Indicators: indicators, Sources: service, Workspace: workspaces,
		Alerts: alerts, Reconciler: reconciler, Channels: channels, Scripts: scripts, Identity: ids, Audit: audit.NewService(store, clk), Clock: clk, Log: log,
		Imports: imports, MaxImportBytes: -1, Exports: store, MaxExportBars: maxExportBars, Adjuster: adjuster,
		SignInsChanged: gateway.Recheck,
	}
	for _, p := range opts.Server.TrustedProxies {
		services.TrustedProxies = append(services.TrustedProxies, netip.MustParsePrefix(p)) // config validated it
	}
	if opts.Mode == config.ModeServer {
		mb, _ := strconv.ParseInt(opts.Server.MaxImportMB, 10, 64) // config validated it
		services.MaxImportBytes = mb << 20
		if services.Sessions, err = newSessions(sessionStore, opts.Auth, log); err != nil {
			return err
		}
		if services.Passkeys, services.OIDC, err = signInMethods(opts.Config); err != nil {
			return err
		}
		token, err := ids.SetupToken(ctx)
		if err != nil {
			return err
		}
		if token != "" {
			log.Warn("there is no admin yet: open " + names.origins[0] + "/setup and enter the setup token " + token + " to make one; it works until it is used or the server restarts")
		}
	}
	mux := http.NewServeMux()
	httpapi.New(mux, services) //nolint:contextcheck // each operation runs in its request's context
	mux.Handle("GET /api/v1/ws", services.RequireUser(gateway))
	mux.Handle("GET /", webui.Handler())
	app := crossOrigin(names.origins, mux)
	if services.Sessions != nil {
		app = services.Sessions.LoadAndSave(app)
	}
	handler.Store(&app)

	children := []supervise.Child{
		{Name: "persister", Run: persister.Run},
		{Name: "gaps", Run: gaps.Run},
		{Name: "sources", Run: sources.Run},
		{Name: "indicators", Run: indicators.Run},
		{Name: "alerts", Run: engine.Run},
		{Name: "alert drawings", Run: reconciler.Run},
		{Name: "notifications", Run: dispatcher.Run},
		{Name: "candle imports", Run: imports.Run},
		{Name: "source events", Run: (&sourceWatch{sources: service, events: channels, clk: clk, log: log, down: map[string]bool{}, upSince: map[string]time.Time{}}).Run},
		{Name: "catalogue", Run: func(ctx context.Context) error {
			return refreshCatalogues(ctx, store, sources, log)
		}},
	}
	if services.Sessions != nil {
		children = append(children, supervise.Child{Name: "sessions", Run: func(ctx context.Context) error {
			return expireSessions(ctx, sessionStore, clk, log)
		}})
	}
	// The components outlive ctx until the requests they serve are done.
	cctx, stopComponents := context.WithCancel(context.WithoutCancel(ctx))
	defer stopComponents()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = supervise.New(log, clk, children...).Run(cctx)
	}()
	h.started(store.Ping)

	select {
	case err := <-served:
		stopComponents()
		<-stopped
		return fmt.Errorf("serve http: %w", err)
	case <-ctx.Done():
	}
	// NFR-REL-04: unready, drain requests and close WebSockets (1001, as ctx
	// ended), then stop the components in reverse, the persister last.
	h.stopping()
	delay := opts.ShutdownDelayDuration()
	if delay > 0 {
		log.Info("answering /readyz with 503 before shutting down", "delay", delay.String())
		wait := time.NewTimer(delay)
		<-wait.C
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), drainTimeout-delay)
	defer cancel()
	if err := srv.Shutdown(dctx); err != nil {
		log.Error("not every request ended before the shutdown timeout", logx.KeyErr, err)
	}
	// After the drain, since requests in flight run on reqCtx too; Shutdown
	// does not wait for the hijacked WebSocket connections this closes.
	endRequests(ws.ErrShutdown)
	gateway.Wait()
	stopComponents()
	timer := time.NewTimer(stopTimeout)
	defer timer.Stop()
	select {
	case <-stopped:
		return nil
	case <-timer.C:
		componentsRunning = true
		return fmt.Errorf("the components did not stop within %s", stopTimeout)
	}
}

// store is what Run needs of a database, which both stores provide.
type store interface {
	marketdata.CandleRepository
	marketdata.CandleExportRepository
	marketdata.CorporateActionRepository
	marketdata.InstrumentRepository
	marketdata.HistoryStore
	marketdata.GapStore
	marketdata.SourceRepository
	workspace.Repository
	identity.Repository
	audit.Repository
	alert.Repository
	notify.Repository
	script.Repository
	Migrate(ctx context.Context) error
	Ping(ctx context.Context) error
	CountErrors(failed func())
	SchemaVersions(ctx context.Context) (current, newest int64, err error)
}

// openDatabase opens the configured database, returning its session store,
// which checks expiry against clk, and how to close it.
func openDatabase(ctx context.Context, c config.Config, clk clock.Clock) (store, sessionStore, func() error, error) {
	if c.Database.Driver == "postgres" {
		s, err := postgres.Open(ctx, c.Database.Postgres.DSN)
		if err != nil {
			return nil, nil, nil, err
		}
		release, err := s.HoldServerLock(ctx)
		if err != nil {
			s.Close()
			return nil, nil, nil, err
		}
		return s, s.Sessions(clk), func() error { release(); s.Close(); return nil }, nil
	}
	s, err := sqlite.Open(ctx, cmp.Or(c.Database.SQLite.Path, filepath.Join(c.DataDir, "wickframe.db")))
	if err != nil {
		return nil, nil, nil, err
	}
	return s, s.Sessions(clk), s.Close, nil
}

// migrate applies pending migrations unless told not to, then refuses a
// schema other than the binary's.
func migrate(ctx context.Context, s store, apply bool) error {
	if apply {
		if err := s.Migrate(ctx); err != nil {
			return err
		}
	}
	current, newest, err := s.SchemaVersions(ctx)
	switch {
	case err != nil:
		return err
	case current > newest:
		return fmt.Errorf("the database schema is at migration %d, newer than this binary's %d: a newer Wickframe migrated it, so run that version or a later one", current, newest)
	case current < newest:
		return fmt.Errorf("the database schema is at migration %d and this binary needs %d: set database.migrate to true to migrate it, or run the Wickframe that matches it", current, newest)
	}
	return nil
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
		p.gaps.Resumed(marketdata.Series{InstrumentID: u.InstrumentID, TF: u.Sub.TF}, u.Session, u.After, u.T)
	}
	topic := marketdata.CandleTopic(u.InstrumentID, u.Sub.TF)
	if u.Closed {
		p.hub.Publish(topic, u)
		p.hub.Publish(marketdata.ClosedTopic, u)
	} else {
		p.hub.PublishConflatable(topic, u)
	}
}

// OpenAPI returns the HTTP API's OpenAPI document as YAML.
func OpenAPI() ([]byte, error) {
	doc, err := httpapi.New(http.NewServeMux(), httpapi.Services{}).OpenAPI().YAML()
	if err != nil {
		return nil, fmt.Errorf("openapi: %w", err)
	}
	return doc, nil
}
