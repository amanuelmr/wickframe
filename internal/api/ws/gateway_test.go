// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

var demo = marketdata.CandleTopic(1, marketdata.TF1m)

const allowedOrigin = "http://charts.example.test"

func config(clk clock.Clock) Config {
	return Config{
		Hub: bus.New[marketdata.CandleUpdate](), Backfills: bus.New[marketdata.Gap](), Statuses: bus.New[marketdata.StreamState](),
		Instruments: catalogue{}, LastClosedT: lastClosedT,
		Acquire: users.acquire, Origins: []string{allowedOrigin}, Clock: clk,
	}
}

// start serves a Gateway whose request contexts end when stop is called.
func start(t *testing.T) (hub *bus.Hub[marketdata.CandleUpdate], url string, stop func()) {
	t.Helper()
	cfg := config(clock.System{})
	url, stop = serveGateway(t, cfg)
	return cfg.Hub, url, stop
}

// serveGateway serves a Gateway with cfg and returns its ws:// URL and the
// function that ends its request contexts, as shutdown does.
func serveGateway(t *testing.T, cfg Config) (url string, stop func()) {
	t.Helper()
	g := New(cfg)
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(t.Context()))
	srv := httptest.NewUnstartedServer(g)
	srv.Config.BaseContext = func(net.Listener) context.Context { return ctx }
	srv.Start()
	stop = func() { cancel(ErrShutdown) }
	t.Cleanup(func() {
		stop()
		srv.Close()
		g.Wait()
	})
	return "ws" + strings.TrimPrefix(srv.URL, "http"), stop
}

// seriesUsers counts the users the gateway holds per series.
type seriesUsers struct {
	mu    sync.Mutex
	count map[string]int
}

var users = &seriesUsers{count: map[string]int{}}

func (u *seriesUsers) acquire(in marketdata.Instrument, tf marketdata.Timeframe) func() {
	key := in.Key() + "/" + tf.String()
	u.mu.Lock()
	u.count[key]++
	u.mu.Unlock()
	return func() {
		u.mu.Lock()
		u.count[key]--
		u.mu.Unlock()
	}
}

// demo5m returns the users of fake:DEMO in 5m, the series the tests count.
func (u *seriesUsers) demo5m() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.count["fake:DEMO/5m"]
}

// catalogue holds fake:DEMO as instrument 1 and fake:BROKEN as 2, and fails
// for fake:FAILING.
type catalogue struct {
	marketdata.InstrumentRepository
}

func (catalogue) Instrument(_ context.Context, source, symbol string) (marketdata.Instrument, error) {
	switch source + ":" + symbol {
	case "fake:DEMO":
		return marketdata.Instrument{ID: 1, Source: source, Symbol: symbol}, nil
	case "fake:BROKEN":
		return marketdata.Instrument{ID: 2, Source: source, Symbol: symbol}, nil
	case "fake:FAILING":
		return marketdata.Instrument{}, errors.New("database is locked")
	}
	return marketdata.Instrument{}, marketdata.ErrNotFound
}

// lastClosedT is a store holding the demo series up to 2 minutes, which fails
// for any other series.
func lastClosedT(_ context.Context, in marketdata.Instrument, tf marketdata.Timeframe) (int64, error) {
	if in.ID != 1 || tf != marketdata.TF1m && tf != marketdata.TF5m {
		return 0, errors.New("disk I/O error")
	}
	return 120_000, nil
}

func dial(t *testing.T, url string, protocols ...string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(t.Context(), url, &websocket.DialOptions{Subprotocols: protocols}) //nolint:bodyclose // closed by the library on success
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func write(t *testing.T, c *websocket.Conn, msg string) {
	t.Helper()
	if err := c.Write(t.Context(), websocket.MessageText, []byte(msg)); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func expect(t *testing.T, c *websocket.Conn, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, got, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestSubscribeRepliesThenStreamsCandles(t *testing.T) {
	hub, url, _ := start(t)
	hub.Publish(demo, marketdata.CandleUpdate{T: 60_000, O: 1, H: 3, L: 0.5, C: 2, V: 0})
	c := dial(t, url, Protocol)

	write(t, c, `{"type":"subscribe","id":"r1","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)
	expect(t, c, `{"type":"candle","sub":"c1","seq":1,"t":60000,"o":1,"h":3,"l":0.5,"c":2,"v":0,"state":"forming","rev":0}`)

	hub.Publish(demo, marketdata.CandleUpdate{T: 60_000, O: 1, H: 3, L: 0.5, C: 2.5, V: 7, Closed: true, Rev: 1})
	expect(t, c, `{"type":"candle","sub":"c1","seq":2,"t":60000,"o":1,"h":3,"l":0.5,"c":2.5,"v":7,"state":"closed","rev":1}`)
}

func TestSubscriberGetsAClosedBarTheStoreDoesNotHaveYet(t *testing.T) {
	hub, url, _ := start(t) // the store's newest bar opens at 120000
	hub.Publish(demo, marketdata.CandleUpdate{T: 180_000, O: 1, H: 1, L: 1, C: 1, Closed: true})
	hub.PublishConflatable(demo, marketdata.CandleUpdate{T: 240_000, O: 1, H: 1, L: 1, C: 1})
	c := dial(t, url, Protocol)

	write(t, c, `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)
	expect(t, c, `{"type":"candle","sub":"c1","seq":1,"t":180000,"o":1,"h":1,"l":1,"c":1,"v":0,"state":"closed","rev":0}`)
	expect(t, c, `{"type":"candle","sub":"c1","seq":2,"t":240000,"o":1,"h":1,"l":1,"c":1,"v":0,"state":"forming","rev":0}`)
}

func TestABackfilledGapIsSentToTheSubscriptionsOfItsSeries(t *testing.T) {
	cfg := config(clock.System{})
	url, _ := serveGateway(t, cfg)
	gap := func(tf marketdata.Timeframe, from, to int64) {
		cfg.Backfills.Publish(marketdata.CandleTopic(1, tf), marketdata.Gap{Range: marketdata.Range{From: from, To: to}, Status: marketdata.GapBackfilled})
	}
	gap(marketdata.TF1m, 0, 60_000) // before anyone subscribed
	c := dial(t, url, Protocol)
	write(t, c, subscribeMsg("c1", "1m"))
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)
	write(t, c, subscribeMsg("c5", "5m"))
	expect(t, c, `{"type":"subscribed","sub":"c5","seq":0,"lastClosedT":120000}`)

	gap(marketdata.TF1m, 180_000, 300_000)
	expect(t, c, `{"type":"backfilled","sub":"c1","from":180000,"to":300000}`)
	gap(marketdata.TF5m, 300_000, 900_000)
	expect(t, c, `{"type":"backfilled","sub":"c5","from":300000,"to":900000}`)
}

func TestASubscriptionIsToldItsStreamIsDownAndWhenItIsBack(t *testing.T) {
	cfg := config(clock.System{})
	url, _ := serveGateway(t, cfg)
	cfg.Statuses.Publish(demo, marketdata.StreamDisconnected) // before anyone subscribed
	c := dial(t, url, Protocol)
	write(t, c, subscribeMsg("c1", "1m"))
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)
	expect(t, c, `{"type":"status","sub":"c1","source":"fake","state":"disconnected"}`)

	cfg.Statuses.Publish(demo, marketdata.StreamConnected)
	expect(t, c, `{"type":"status","sub":"c1","source":"fake","state":"connected"}`)
	cfg.Statuses.Publish(demo, marketdata.StreamDisabled)
	expect(t, c, `{"type":"status","sub":"c1","source":"fake","state":"disabled"}`)
}

func TestInvalidMessagesGetAnErrorAndKeepTheConnection(t *testing.T) {
	_, url, _ := start(t)
	c := dial(t, url, Protocol)

	for _, tt := range []struct{ msg, want string }{
		{`not json`, `{"type":"error","code":"invalid_message","message":"message is not valid JSON"}`},
		{`{"type":"ping","id":"p"}`, `{"type":"pong","id":"p"}`},
		{`{"type":"ping"}`, `{"type":"pong"}`},
		{`{"type":"hello","id":"h"}`, `{"type":"error","id":"h","code":"invalid_message","message":"unknown message type hello"}`},
		{`{"type":"subscribe","sub":"s","channel":"status"}`, `{"type":"error","sub":"s","code":"invalid_message","message":"only the candles, summary and layout channels are supported, with a sub id"}`},
		{`{"type":"unsubscribe","sub":"nope"}`, `{"type":"error","sub":"nope","code":"invalid_message","message":"no subscription nope"}`},
		{`{"type":"subscribe","sub":"s","channel":"candles","instrument":"x:Y","tf":"1m"}`, `{"type":"error","sub":"s","code":"unknown_instrument","message":"unknown instrument x:Y"}`},
		{`{"type":"subscribe","sub":"s","channel":"candles","instrument":"fake:DEMO","tf":"7m"}`, `{"type":"error","sub":"s","code":"invalid_message","message":"unknown timeframe 7m"}`},
	} {
		write(t, c, tt.msg)
		expect(t, c, tt.want)
	}
}

func TestConnectionWithoutTheSubprotocolIsClosedWith1008(t *testing.T) {
	_, url, _ := start(t)
	c := dial(t, url)

	_, _, err := c.Read(t.Context())
	if got := websocket.CloseStatus(err); got != websocket.StatusPolicyViolation {
		t.Fatalf("close status = %v (%v), want 1008", got, err)
	}
}

func TestShutdownClosesWith1001(t *testing.T) {
	_, url, stop := start(t)
	c := dial(t, url, Protocol)
	write(t, c, `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)

	stop()
	_, _, err := c.Read(t.Context())
	if got := websocket.CloseStatus(err); got != websocket.StatusGoingAway {
		t.Fatalf("close status = %v (%v), want 1001", got, err)
	}
}

func TestStoreFailureClosesWith1011(t *testing.T) {
	for _, key := range []string{"fake:BROKEN", "fake:FAILING"} {
		_, url, _ := start(t)
		c := dial(t, url, Protocol)
		write(t, c, `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"`+key+`","tf":"1m"}`)

		_, _, err := c.Read(t.Context())
		if got := websocket.CloseStatus(err); got != websocket.StatusInternalError {
			t.Fatalf("%s: close status = %v (%v), want 1011", key, got, err)
		}
	}
}

func TestASubscriptionHoldsItsSeriesUntilTheConnectionEnds(t *testing.T) {
	_, url, _ := start(t)
	c := dial(t, url, Protocol)
	write(t, c, `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"5m"}`)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)
	if n := users.demo5m(); n != 1 {
		t.Fatalf("fake:DEMO 5m has %d users while subscribed, want 1", n)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	deadline := time.After(5 * time.Second)
	for users.demo5m() != 0 {
		select {
		case <-deadline:
			t.Fatalf("fake:DEMO 5m still has %d users after the connection closed", users.demo5m())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

var _ http.Handler = (*Gateway)(nil)
