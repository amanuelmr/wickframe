// SPDX-License-Identifier: AGPL-3.0-only

//go:build nightly

package ws

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/race"
)

// manyInstruments lists fake:DEMO001 and on, each with its number as its ID.
type manyInstruments struct {
	marketdata.InstrumentRepository
}

func (manyInstruments) Instrument(_ context.Context, source, symbol string) (marketdata.Instrument, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(symbol, "DEMO"), 10, 32)
	if err != nil {
		return marketdata.Instrument{}, marketdata.ErrNotFound
	}
	return marketdata.Instrument{ID: int32(n), Source: source, Symbol: symbol, Status: marketdata.StatusActive}, nil
}

// TestLoad_QS5_NFRPERF04 runs NFR-PERF-04's load through the gateway: 200
// clients on 500 streamed instruments, each updating ten times a second and
// closing a bar every second. A tenth of the clients, subscribed to as many as
// a connection may, read one frame a second.
// The healthy clients' updates must arrive within 100 ms of their publish at
// p95, and the throttled clients must be disconnected as falling behind, 1013
// (NFR-REL-05). Their buffers are full by then, so they see no close frame.
func TestLoad_QS5_NFRPERF04(t *testing.T) {
	const (
		clients     = 200
		slow        = clients / 10
		instruments = 500
		perClient   = 25
		run         = time.Minute
		budget      = 100 * time.Millisecond
	)
	cfg := config(clock.System{})
	cfg.Instruments = manyInstruments{}
	cfg.LastClosedT = func(context.Context, marketdata.Instrument, marketdata.Timeframe) (int64, error) { return 0, nil }
	reg := prometheus.NewRegistry()
	cfg.Metrics = reg
	// Small socket buffers, so a throttled client's writes stall within the
	// run rather than after megabytes; healthy clients keep up regardless.
	g := New(cfg)
	srv := httptest.NewUnstartedServer(g)
	srv.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		_ = c.(*net.TCPConn).SetWriteBuffer(64 << 10)
		return ctx
	}
	srv.Start()
	t.Cleanup(func() { srv.Close(); g.Wait() })
	url := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Each update's close is its index in published, which holds its time.
	var (
		wall      clock.System
		mu        sync.Mutex
		published []time.Time
		took      []time.Duration
	)
	ctx, cancel := context.WithTimeout(t.Context(), run+time.Minute)
	defer cancel()
	conns := make([]*websocket.Conn, clients)
	for i := range conns {
		opts := &websocket.DialOptions{Subprotocols: []string{Protocol}}
		if i < slow {
			opts.HTTPClient = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				c, err := new(net.Dialer).DialContext(ctx, network, addr)
				if err == nil {
					err = c.(*net.TCPConn).SetReadBuffer(4096)
				}
				return c, err
			}}}
		}
		c, _, err := websocket.Dial(ctx, url, opts) //nolint:bodyclose // closed by the library on success
		if err != nil {
			t.Fatalf("dial client %d: %v", i, err)
		}
		c.SetReadLimit(1 << 20)
		conns[i] = c
	}
	var readers sync.WaitGroup
	for i, c := range conns {
		readers.Go(func() {
			defer func() { _ = c.CloseNow() }()
			subs := perClient
			if i < slow {
				subs = maxSubscriptions // the most for the server to queue
			}
			for j := range subs {
				n := (i*perClient+j)%instruments + 1
				msg := fmt.Sprintf(`{"type":"subscribe","id":"r%d","sub":"s%d","channel":"candles","instrument":"fake:DEMO%03d","tf":"1m"}`, j, j, n)
				if c.Write(ctx, websocket.MessageText, []byte(msg)) != nil {
					return
				}
				time.Sleep(time.Second / subscribeRate * 11 / 10) // within the rate limit
			}
			for {
				if i < slow {
					select {
					case <-time.After(time.Second):
					case <-ctx.Done():
						return
					}
				}
				_, b, err := c.Read(ctx)
				if err != nil {
					return
				}
				var m struct {
					Type string  `json:"type"`
					C    float64 `json:"c"`
				}
				if i < slow || json.Unmarshal(b, &m) != nil || m.Type != "candle" {
					continue
				}
				at := wall.Now()
				mu.Lock()
				took = append(took, at.Sub(published[int(m.C)]))
				mu.Unlock()
			}
		})
	}

	time.Sleep(maxSubscriptions * time.Second / subscribeRate * 12 / 10) // for every subscription
	tick := time.NewTicker(100 * time.Millisecond)
	for k, end := 0, wall.Now().Add(run); wall.Now().Before(end); k++ {
		<-tick.C
		bar := int64(k/10+1) * 60_000
		for n := 1; n <= instruments; n++ {
			mu.Lock()
			i := len(published)
			published = append(published, wall.Now())
			mu.Unlock()
			u := marketdata.CandleUpdate{T: bar, O: 1, H: float64(i), L: 1, C: float64(i), Closed: k%10 == 9}
			if u.Closed {
				cfg.Hub.Publish(marketdata.CandleTopic(int32(n), marketdata.TF1m), u)
			} else {
				cfg.Hub.PublishConflatable(marketdata.CandleTopic(int32(n), marketdata.TF1m), u)
			}
		}
	}
	tick.Stop()
	// While the healthy clients are still connected.
	eventually(t, reg, fmt.Sprintf(`wickframe_ws_disconnects_total{code="1013"} %d`, slow), "wickframe_ws_clients 180")
	for i, c := range conns[slow:] {
		if err := c.Close(websocket.StatusNormalClosure, ""); err != nil {
			t.Errorf("healthy client %d was disconnected: %v", slow+i, err)
		}
	}
	cancel()
	readers.Wait()

	slices.Sort(took)
	if len(took) == 0 {
		t.Fatal("the healthy clients read no updates")
	}
	p50, p95, p99 := took[len(took)/2], took[len(took)*95/100], took[len(took)*99/100]
	t.Logf("QS5: %d clients (%d throttled), %d instruments, %d updates published, %d read by healthy clients: publish to read p50 %v, p95 %v, p99 %v (budget %v)",
		clients, slow, instruments, len(published), len(took), p50, p95, p99, budget)
	if p95 > budget && !race.Enabled {
		t.Errorf("p95 %v, want at most %v", p95, budget)
	}
}
