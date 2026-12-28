// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// alertMarket gives the alert engine the stored instruments and bars, and
// the streams.
type alertMarket struct {
	store   store
	sources *marketdata.Registry
}

func (m alertMarket) Acquire(in marketdata.Instrument, tf marketdata.Timeframe) func() {
	return m.sources.Acquire(in, tf)
}

func (m alertMarket) Instrument(ctx context.Context, key string) (marketdata.Instrument, error) {
	source, symbol, ok := marketdata.ParseInstrumentKey(key)
	if !ok {
		return marketdata.Instrument{}, fmt.Errorf("instrument key %q: %w", key, marketdata.ErrNotFound)
	}
	return m.store.Instrument(ctx, source, symbol) //nolint:wrapcheck // the store names the operation
}

func (m alertMarket) Closed(ctx context.Context, r marketdata.CandleRange) ([]marketdata.Candle, error) {
	return m.store.Candles(ctx, r) //nolint:wrapcheck // the store names the operation
}

// alertIndicators gives the alert engine the indicator cache charts use
// (ADR-0010).
type alertIndicators struct{ cache *cache.Cache }

func (i alertIndicators) Acquire(ctx context.Context, in marketdata.Instrument, tf marketdata.Timeframe, id string, params map[string]any) (alert.IndicatorHandle, error) {
	// Alerts evaluate raw bars (07-alerts §2).
	return i.cache.Acquire(ctx, in, tf, marketdata.Raw, id, params) //nolint:wrapcheck // the cache names the indicator
}

// alertMetrics are the alert engine's metrics (07-alerts §8).
type alertMetrics struct {
	active    prometheus.Gauge
	took, lag prometheus.Histogram
	fired     *prometheus.CounterVec
}

func newAlertMetrics(reg prometheus.Registerer) alertMetrics {
	f := promauto.With(reg)
	buckets := []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}
	return alertMetrics{
		active: f.NewGauge(prometheus.GaugeOpts{Name: "wickframe_alerts_active", Help: "Enabled alerts the engine evaluates."}),
		took:   f.NewHistogram(prometheus.HistogramOpts{Name: "wickframe_alert_eval_duration_seconds", Help: "How long evaluating one update of a series took.", Buckets: buckets}),
		lag:    f.NewHistogram(prometheus.HistogramOpts{Name: "wickframe_alert_eval_lag_seconds", Help: "From an update reaching the engine to its evaluation being stored.", Buckets: buckets}),
		fired:  f.NewCounterVec(prometheus.CounterOpts{Name: "wickframe_alerts_fired_total", Help: "Alert firings."}, []string{"policy", "late"}),
	}
}

func (m alertMetrics) Active(n int) { m.active.Set(float64(n)) }

func (m alertMetrics) Evaluated(took, lag time.Duration) {
	m.took.Observe(took.Seconds())
	m.lag.Observe(lag.Seconds())
}

func (m alertMetrics) Fired(p alert.Policy, late bool) {
	m.fired.WithLabelValues(string(p), strconv.FormatBool(late)).Inc()
}
