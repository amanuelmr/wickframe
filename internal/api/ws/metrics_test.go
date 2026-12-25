// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// scrape returns reg's metrics in the text format.
func scrape(t *testing.T, reg *prometheus.Registry) string {
	t.Helper()
	rec := httptest.NewRecorder()
	promhttp.HandlerFor(reg, promhttp.HandlerOpts{}).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

// eventually waits up to 5 s for every line in want to be scraped from reg.
func eventually(t *testing.T, reg *prometheus.Registry, want ...string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		got = scrape(t, reg)
		missing := false
		for _, line := range want {
			missing = missing || !strings.Contains(got, "\n"+line+"\n")
		}
		if !missing {
			return
		}
	}
	t.Fatalf("metrics lack one of %q:\n%s", want, got)
}

func TestTheGatewayCountsClientsSubscriptionsMessagesAndDisconnects(t *testing.T) {
	reg := prometheus.NewRegistry()
	cfg := config(clock.System{})
	cfg.Metrics = reg
	url, stop := serveGateway(t, cfg)
	cfg.Hub.Publish(demo, marketdata.CandleUpdate{T: 60_000, O: 1, H: 3, L: 0.5, C: 2})

	c := dial(t, url, Protocol)
	write(t, c, `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)
	expect(t, c, `{"type":"candle","sub":"c1","seq":1,"t":60000,"o":1,"h":3,"l":0.5,"c":2,"v":0,"state":"forming","rev":0}`)
	eventually(t, reg, "wickframe_ws_clients 1", "wickframe_ws_subscriptions 1",
		`wickframe_ws_messages_sent_total{type="subscribed"} 1`, `wickframe_ws_messages_sent_total{type="candle"} 1`)
	if got := scrape(t, reg); strings.Contains(got, "DEMO") {
		t.Errorf("a symbol is a label:\n%s", got)
	}
	write(t, c, `{"type":"unsubscribe","sub":"c1"}`)
	eventually(t, reg, "wickframe_ws_subscriptions 0")

	left := dial(t, url, Protocol)
	_ = left.Close(websocket.StatusNormalClosure, "")
	eventually(t, reg, `wickframe_ws_disconnects_total{code="1000"} 1`, "wickframe_ws_clients 1")
	gone := dial(t, url, Protocol)
	_ = gone.CloseNow()
	eventually(t, reg, `wickframe_ws_disconnects_total{code="1006"} 1`, "wickframe_ws_clients 1")

	broken := dial(t, url, Protocol)
	write(t, broken, `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"fake:BROKEN","tf":"1m"}`)
	_, _, _ = broken.Read(t.Context())
	eventually(t, reg, `wickframe_ws_disconnects_total{code="1011"} 1`)

	write(t, c, `{"type":"subscribe","sub":"c2","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`)
	expect(t, c, `{"type":"subscribed","sub":"c2","seq":0,"lastClosedT":120000}`)
	// Dropped without echoing the server's close, so its read ends with no
	// close code, as one that loses the race with the shutdown's close does.
	dropped := dial(t, url, Protocol)
	eventually(t, reg, "wickframe_ws_clients 2")
	stop()
	_ = dropped.CloseNow()
	for err := error(nil); err == nil; {
		_, _, err = c.Read(t.Context())
	}
	eventually(t, reg, `wickframe_ws_disconnects_total{code="1001"} 2`, "wickframe_ws_clients 0", "wickframe_ws_subscriptions 0")
}

func TestAClientThatDropsWhenItsRequestEndsWithoutShutdownCounts1006(t *testing.T) {
	reg := prometheus.NewRegistry()
	cfg := config(clock.System{})
	cfg.Metrics = reg
	g := New(cfg)
	end := make(chan context.CancelFunc, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		end <- cancel
		g.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(func() {
		srv.Close()
		g.Wait()
	})
	c := dial(t, "ws"+strings.TrimPrefix(srv.URL, "http"), Protocol)
	eventually(t, reg, "wickframe_ws_clients 1")
	// The request's context ends as when a client drops, and the client goes
	// without answering the close that follows.
	(<-end)()
	_ = c.CloseNow()
	eventually(t, reg, `wickframe_ws_disconnects_total{code="1006"} 1`, "wickframe_ws_clients 0")
}
