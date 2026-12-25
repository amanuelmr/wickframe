// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/netip"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/notify/channel"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/httpx"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// newTransport returns how channels reach receivers under the mode's SSRF
// policy.
func newTransport(c config.Config, clk clock.Clock) channel.Transport {
	p := httpx.Policy{Mode: httpx.ModeServer}
	if c.Mode == config.ModePersonal {
		p.Mode = httpx.ModePersonal
	}
	for _, s := range c.Notify.AllowPrivateHosts {
		p.Allow = append(p.Allow, netip.MustParsePrefix(s)) // config validated it
	}
	return channel.Transport{
		HTTPS:  httpx.NewClient(p, httpx.ClientOptions{}),
		HTTP:   httpx.NewClient(p, httpx.ClientOptions{AllowHTTP: true}),
		Dialer: &net.Dialer{Timeout: 5 * time.Second, Control: p.Control},
		Now:    clk.Now,
	}
}

// alertMessages builds a notification's message from its alert event.
type alertMessages struct {
	repo alert.Repository
	url  string // the alerts page
}

func (m alertMessages) Message(ctx context.Context, event id.ID) (notify.Message, error) {
	o, ev, err := m.repo.Event(ctx, event)
	if err != nil {
		return notify.Message{}, fmt.Errorf("alert event %s: %w", event, err)
	}
	msg := notify.Message{
		Instrument: o.Instrument, Timeframe: o.TF.String(), Price: math.NaN(), Values: map[string]float64{},
		Time: time.UnixMilli(ev.BarT), FiredAt: time.UnixMilli(ev.FiredAt), Late: ev.Late, URL: m.url,
		Template: o.Message, AlertID: o.ID.String(), EventID: ev.ID.String(),
	}
	msg.Alert.Name = o.Name
	c := o.Condition
	for _, op := range []struct {
		o *alert.Operand
		v alert.Num
	}{{&c.A, ev.Values.A}, {c.B, ev.Values.B}, {c.Upper, ev.Values.Upper}} {
		switch {
		case op.o == nil:
		case op.o.Kind == alert.Price:
			msg.Price, msg.Values["price"] = float64(op.v), float64(op.v)
		case op.o.Kind == alert.Indicator:
			msg.Values[op.o.Output] = float64(op.v)
		}
	}
	return msg, nil
}

type notifyMetrics struct {
	total *prometheus.CounterVec
	took  *prometheus.HistogramVec
}

func newNotifyMetrics(reg prometheus.Registerer) notifyMetrics {
	f := promauto.With(reg)
	return notifyMetrics{
		total: f.NewCounterVec(prometheus.CounterOpts{Name: "wickframe_notifications_total", Help: "Notification delivery attempts."}, []string{"kind", "result"}),
		took: f.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wickframe_notification_delivery_seconds", Help: "How long a delivery attempt took.", Buckets: prometheus.ExponentialBuckets(0.01, 4, 8),
		}, []string{"kind"}),
	}
}

func (m notifyMetrics) Delivered(kind notify.Kind, r notify.Result, took time.Duration) {
	m.total.WithLabelValues(string(kind), string(r)).Inc()
	m.took.WithLabelValues(string(kind)).Observe(took.Seconds())
}
