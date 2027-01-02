// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/fake"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
)

// serve runs the server until the test ends, and returns a func that calls
// its API, decoding the answer into out if set, and returns the status.
func serve(t *testing.T) func(method, path, body string, out any) int {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	opts := options(t, t.TempDir(), nil) // before the cleanup below, which closes the database
	go func() { done <- Run(ctx, ln, opts, slog.New(slog.DiscardHandler)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
	})
	base := "http://" + ln.Addr().String()
	waitReady(t, ln.Addr().String())
	return func(method, path, body string, out any) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatalf("%s %s: %v in %s", method, path, err, b)
			}
		}
		return res.StatusCode
	}
}

func TestTheServerFiresAnAlertOnTheFakeMarketWithNoBrowserOpen_FRALERT09(t *testing.T) {
	call := serve(t)
	var a struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if code := call(http.MethodPost, "/api/v1/alerts", `{"name":"over 1","instrument":"fake:DEMO","tf":"1m","policy":"once",
		"condition":{"op":"greater_than","a":{"kind":"price"},"b":{"kind":"value","value":1}}}`, &a); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/alerts = %d", code)
	}
	var events struct {
		Items []struct {
			Values struct {
				A *float64 `json:"a"`
			} `json:"values"`
		} `json:"items"`
	}
	// The fake market ticks once a second, around 100.
	for deadline := time.Now().Add(15 * time.Second); len(events.Items) == 0 && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		call(http.MethodGet, "/api/v1/alerts/"+a.ID+"/events", "", &events)
	}
	if len(events.Items) != 1 || events.Items[0].Values.A == nil || *events.Items[0].Values.A <= 1 {
		t.Fatalf("events = %+v, want one firing on a price over 1", events.Items)
	}
	call(http.MethodGet, "/api/v1/alerts/"+a.ID, "", &a)
	if a.Status != "paused" {
		t.Errorf("status after a once alert fired = %q, want paused", a.Status)
	}
}

func TestAnAlertOnADrawingFollowsItAndIsDeletedWithIt_FRALERT03(t *testing.T) {
	call := serve(t)
	var layouts struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	call(http.MethodGet, "/api/v1/layouts", "", &layouts)
	lay := layouts.Items[0].ID
	const did = "019b3a00-0000-7000-8000-000000000003"
	drawAt := func(version int, p string) {
		t.Helper()
		body := `{"layout":"` + lay + `","instrument":"fake:DEMO","upserts":[{"id":"` + did + `","tool":"horizontal_line",` +
			`"anchors":[{"t":1767225600000,"p":` + p + `}],"style":{"color":"ink","width":1,"dash":false},"v":1,"z":0,"locked":false,"hidden":false,"version":` + strconv.Itoa(version) + `}]}`
		if code := call(http.MethodPost, "/api/v1/drawings:batchUpdate", body, nil); code != http.StatusOK {
			t.Fatalf("drawing at %s = %d", p, code)
		}
	}
	drawAt(0, "1000")
	var a struct {
		ID        string `json:"id"`
		Condition struct {
			B struct {
				Value float64 `json:"value"`
			} `json:"b"`
		} `json:"condition"`
	}
	if code := call(http.MethodPost, "/api/v1/alerts", `{"name":"over the line","instrument":"fake:DEMO","tf":"1m","policy":"once",
		"condition":{"op":"crosses_above","a":{"kind":"price"},"drawing":{"layout":"`+lay+`","id":"`+did+`"}}}`, &a); code != http.StatusCreated || a.Condition.B.Value != 1000 {
		t.Fatalf("POST /api/v1/alerts = %d with b %v, want 201 at the line's 1000", code, a.Condition.B.Value)
	}
	drawAt(1, "2000")
	if call(http.MethodGet, "/api/v1/alerts/"+a.ID, "", &a); a.Condition.B.Value != 2000 {
		t.Errorf("after moving the line to 2000 the alert compares with %v", a.Condition.B.Value)
	}
	del := `{"layout":"` + lay + `","instrument":"fake:DEMO","deletes":[{"id":"` + did + `","version":2}]}`
	if code := call(http.MethodPost, "/api/v1/drawings:batchUpdate", del, nil); code != http.StatusOK {
		t.Fatalf("deleting the line = %d", code)
	}
	if code := call(http.MethodGet, "/api/v1/alerts/"+a.ID, "", nil); code != http.StatusNotFound {
		t.Errorf("the alert of a deleted line answers %d, want 404", code)
	}
}

// outageRig runs the market data pipeline and the alert engine on a fake
// source playing steps, in the caller's synctest bubble.
func outageRig(t *testing.T, steps []fake.Step) (*alert.Service, *sqlite.Store) {
	t.Helper()
	clk := clock.System{} // the bubble's time, which starts on a minute
	log := slog.New(slog.DiscardHandler)
	conn := fake.New(fake.Scenario{Price: 99, Steps: steps}, clk)
	store := openStore(t, t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	keys, err := secret.NewKeyring(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	t.Cleanup(func() { cancel(); running.Wait() })
	hub, backfills := bus.New[marketdata.CandleUpdate](), bus.New[marketdata.Gap]()
	pub := &publisher{hub: hub, log: log}
	var service *marketdata.SourceService
	sources := marketdata.NewRegistry(ctx, func(s marketdata.Source) (marketdata.Connector, error) { return service.Build(s) }, store, pub, bus.New[marketdata.StreamState](), clk, log)
	service = marketdata.NewSourceService(store, keys, []marketdata.ConnectorType{{
		Info: conn.Info(), New: func(_, _ map[string]string) (marketdata.Connector, error) { return conn, nil },
	}}, sources, clk, log)
	pub.gaps = marketdata.NewGaps(store, marketdata.NewHistory(store, store, clk, sources), hub, backfills, clk, log)
	if err := service.Start(ctx, []string{"fake"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := marketdata.SyncCatalogue(ctx, store, "fake", conn); err != nil {
		t.Fatal(err)
	}
	engine := alert.NewEngine(alert.EngineConfig{
		Repo: store, Market: alertMarket{store, sources}, Candles: hub, Gaps: backfills,
		Metrics: newAlertMetrics(prometheus.NewRegistry()), Clock: clk, Log: log,
	})
	for _, run := range []func(context.Context) error{marketdata.NewPersister(store, hub).Run, pub.gaps.Run, sources.Run, engine.Run} {
		running.Go(func() { _ = run(ctx) })
	}
	return alert.NewService(store, clk, engine.Changed), store
}

func TestAnOutagesBarsAreBackfilledAndFireLateInOrder_QS3(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, store := outageRig(t, []fake.Step{
			{Kind: fake.Close, Wait: time.Minute, Price: 99},
			{Kind: fake.Disconnect},
			{Kind: fake.Miss, Wait: time.Minute, Price: 99.5},
			{Kind: fake.Miss, Wait: time.Minute, Price: 101},
			{Kind: fake.Close, Wait: time.Minute, Price: 102},
			{Kind: fake.Tick, Wait: time.Hour},
		})
		clk := clock.System{}
		owner := id.New(clk.Now())
		add := func(op alert.Op) alert.Alert {
			a, err := svc.Create(t.Context(), owner, alert.Alert{
				Name: string(op), Instrument: "fake:DEMO", TF: marketdata.TF1m, Policy: alert.OncePerBarClose,
				Condition: alert.Condition{Op: op, A: alert.Operand{Kind: alert.Price}, B: &alert.Operand{Kind: alert.Value, Value: 100}},
			})
			if err != nil {
				t.Fatal(err)
			}
			return a
		}
		cross, above := add(alert.CrossesAbove), add(alert.GreaterThan)
		fired := func(a alert.Alert) []string {
			es, err := svc.Events(t.Context(), owner, a.ID, id.Nil, 10)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, e := range slices.Backward(es) {
				s := time.UnixMilli(e.BarT).UTC().Format("15:04")
				if e.Late {
					s += " late"
				}
				out = append(out, s)
			}
			return out
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()

		if got := fired(cross); !slices.Equal(got, []string{"00:02 late"}) {
			t.Errorf("crossing 100 fired on %q, want 00:02, missed in the outage, late", got)
		}
		if got := fired(above); !slices.Equal(got, []string{"00:02 late", "00:03"}) {
			t.Errorf("closing above 100 fired on %q, want 00:02 late, then 00:03 live", got)
		}
		if due, err := store.Claim(t.Context(), clk.Now().UnixMilli(), clk.Now().UnixMilli(), 10); err != nil || len(due) != 3 {
			t.Errorf("outbox = %d rows, %v; want one for each of the 3 firings", len(due), err)
		}
	})
}

// Alerts evaluate raw bars, whatever adjustment a chart shows (07-alerts §2),
// so a split never moves an alert's threshold or replays its state.
func TestAlertIndicatorsReadRawBars_FRDATA12(t *testing.T) {
	c := cache.New(cache.Registry(indicator.Builtins), nil, nil, bus.New[marketdata.CandleUpdate](), bus.New[marketdata.Gap](), bus.New[cache.Event](), slog.New(slog.DiscardHandler))
	h, err := alertIndicators{c}.Acquire(t.Context(), marketdata.Instrument{ID: 1}, marketdata.TF1D, "sma", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	if adj := h.(*cache.Handle).Key().Adjust; adj != marketdata.Raw {
		t.Errorf("an alert's indicator reads bars adjusted %q, want raw", adj)
	}
}
