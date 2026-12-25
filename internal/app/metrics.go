// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"cmp"
	"context"
	"net/http"
	"runtime"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// newMetrics returns this process's registry (12-observability §2), with the
// runtime collectors and wickframe_build_info.
func newMetrics(version string) *prometheus.Registry {
	commit := Commit()
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	promauto.With(reg).NewGauge(prometheus.GaugeOpts{
		Name: "wickframe_build_info", Help: "Always 1, labelled with the build.",
		ConstLabels: prometheus.Labels{"version": version, "commit": commit, "go": runtime.Version()},
	}).Set(1)
	return reg
}

// Commit returns the commit the binary was built from, which go build embeds
// with -buildvcs, or "unknown".
func Commit() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return "unknown"
}

// instrument counts and times requests by the ServeMux pattern that served
// them, never the raw path.
func instrument(reg prometheus.Registerer, clk clock.Clock, next http.Handler) http.Handler {
	f := promauto.With(reg)
	requests := f.NewCounterVec(prometheus.CounterOpts{
		Name: "wickframe_http_requests_total", Help: "HTTP requests, by route, method and status code.",
	}, []string{"route", "method", "code"})
	durations := f.NewHistogramVec(prometheus.HistogramOpts{
		Name: "wickframe_http_request_duration_seconds", Help: "How long HTTP requests took, by route and method.",
	}, []string{"route", "method"})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := clk.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		// A ServeMux sets r.Pattern to the pattern it matched.
		route, method := cmp.Or(r.Pattern, "unmatched"), r.Method
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		default:
			method = "other" // a client picks the method, so it is not a label as is
		}
		requests.WithLabelValues(route, method, strconv.Itoa(rec.code)).Inc()
		durations.WithLabelValues(route, method).Observe(clk.Now().Sub(start).Seconds())
	})
}

// statusRecorder notes the status code a handler sent.
type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController and the WebSocket upgrade reach the
// connection.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// registerSourceMetrics adds wickframe_source_state and
// wickframe_catalogue_sync_duration_seconds for sources.
func registerSourceMetrics(reg prometheus.Registerer, sources *marketdata.Registry) {
	reg.MustRegister(sourceStates{sources, prometheus.NewDesc("wickframe_source_state",
		"1 for the state each data source is in, 0 for the others.", []string{"source", "state"}, nil)})
	synced := promauto.With(reg).NewHistogramVec(prometheus.HistogramOpts{
		Name: "wickframe_catalogue_sync_duration_seconds", Help: "How long a data source's instrument catalogue sync took.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
	}, []string{"source"})
	sources.CatalogueSynced = func(source string, took time.Duration) { synced.WithLabelValues(source).Observe(took.Seconds()) }
}

// sourceStates reads each source's state when scraped.
type sourceStates struct {
	reg  *marketdata.Registry
	desc *prometheus.Desc
}

func (s sourceStates) Describe(ch chan<- *prometheus.Desc) { ch <- s.desc }

func (s sourceStates) Collect(ch chan<- prometheus.Metric) {
	for _, slug := range s.reg.Applied() {
		state := s.reg.Status(slug).State
		for _, each := range []marketdata.SourceState{marketdata.SourceConnected, marketdata.SourceConnecting, marketdata.SourceFailed, marketdata.SourceDisabled} {
			v := 0.0
			if each == state {
				v = 1
			}
			ch <- prometheus.MustNewConstMetric(s.desc, prometheus.GaugeValue, v, slug, string(each))
		}
	}
}

// scrapeTimeout bounds the database query a scrape of the outbox makes.
const scrapeTimeout = 5 * time.Second

// registerOutboxMetrics adds wickframe_outbox_pending and
// wickframe_outbox_dead_letters, counted in the database when scraped.
func registerOutboxMetrics(reg prometheus.Registerer, backlog func(context.Context) (pending, failed int64, err error)) {
	reg.MustRegister(outboxBacklog{
		backlog,
		prometheus.NewDesc("wickframe_outbox_pending", "Notification deliveries waiting to be sent or retried.", nil, nil),
		prometheus.NewDesc("wickframe_outbox_dead_letters", "Notification deliveries that failed for good and wait for a retry by hand.", nil, nil),
	})
}

type outboxBacklog struct {
	backlog         func(context.Context) (pending, failed int64, err error)
	pending, failed *prometheus.Desc
}

func (o outboxBacklog) Describe(ch chan<- *prometheus.Desc) { ch <- o.pending; ch <- o.failed }

// Collect reports nothing when the database does not answer, so the series
// go missing rather than read 0.
func (o outboxBacklog) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), scrapeTimeout)
	defer cancel()
	pending, failed, err := o.backlog(ctx)
	if err != nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(o.pending, prometheus.GaugeValue, float64(pending))
	ch <- prometheus.MustNewConstMetric(o.failed, prometheus.GaugeValue, float64(failed))
}
