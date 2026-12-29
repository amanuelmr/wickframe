// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/webaddr"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// Protocol is the WebSocket sub-protocol the gateway speaks.
const Protocol = "wickframe.v1"

const (
	maxMessageSize   = 64 << 10
	writeTimeout     = 10 * time.Second
	maxSubscriptions = 200 // per connection
	maxIndicators    = 10  // per subscription
	subscribeRate    = 20  // subscribe and unsubscribe messages a second, and the burst
	pingInterval     = 20 * time.Second
	pongTimeout      = 40 * time.Second
	// Catches sessions that expired or ended in another process, such as a
	// password reset from the command line, which call no Recheck.
	recheckInterval = time.Minute
)

// Config is what a Gateway needs.
type Config struct {
	Hub *bus.Hub[marketdata.CandleUpdate]
	// Backfills carries each gap closed under its series' CandleTopic.
	Backfills *bus.Hub[marketdata.Gap]
	// Statuses carries each series' stream going down and coming back under
	// its CandleTopic.
	Statuses    *bus.Hub[marketdata.StreamState]
	Instruments marketdata.InstrumentRepository
	// LastClosedT reads the open time of a series' newest closed candle.
	LastClosedT func(ctx context.Context, in marketdata.Instrument, tf marketdata.Timeframe) (int64, error)
	// Acquire holds a subscribed series in use until release is called.
	Acquire func(in marketdata.Instrument, tf marketdata.Timeframe) (release func())
	// Indicators computes the indicators listed on a subscription.
	Indicators *cache.Cache
	// DayOpen reads the price an instrument's UTC day opened at, false while
	// it has no closed bar.
	DayOpen func(ctx context.Context, in marketdata.Instrument, day int64) (float64, bool, error)
	// Last reads an instrument's newest stored or source bar that closed at or
	// after a time, false when there is none.
	Last func(ctx context.Context, in marketdata.Instrument, since int64) (marketdata.Candle, bool, error)
	// Origins are the browser origins allowed to connect, such as
	// "http://127.0.0.1:7317", compared without case or default ports.
	// Requests without an Origin header are not from a browser page and are
	// allowed.
	Origins []string
	// Layouts carries the changes of layouts, on their workspace.Topic, and
	// MaySee reports whether the user a connection's context is of may see a
	// layout. Without them the layout channel is not served.
	Layouts *bus.Hub[workspace.Event]
	MaySee  func(ctx context.Context, layout id.ID) (bool, error)
	// SignedIn reports whether the session or API token a connection's
	// context signed in with still lets it in. A connection whose does not
	// is closed with 1008; it is checked every minute, when Recheck is
	// called, and before each layout message. Nil keeps every connection.
	SignedIn func(ctx context.Context) (bool, error)
	Clock    clock.Clock
	// Metrics registers the gateway's metrics; nil registers them nowhere.
	Metrics prometheus.Registerer
}

// Gateway serves the candles, summary and layout channels of the protocol.
type Gateway struct {
	cfg   Config
	conns sync.WaitGroup

	mu   sync.Mutex
	live map[chan struct{}]struct{} // asks each connection to check SignedIn

	clients, subscriptions prometheus.Gauge
	sent, disconnects      *prometheus.CounterVec
}

// New returns a Gateway.
func New(cfg Config) *Gateway {
	origins := make([]string, len(cfg.Origins))
	for i, o := range cfg.Origins {
		origins[i] = webaddr.Origin(o)
	}
	cfg.Origins = origins
	f := promauto.With(cfg.Metrics)
	return &Gateway{
		cfg:           cfg,
		live:          map[chan struct{}]struct{}{},
		clients:       f.NewGauge(prometheus.GaugeOpts{Name: "wickframe_ws_clients", Help: "Open WebSocket connections."}),
		subscriptions: f.NewGauge(prometheus.GaugeOpts{Name: "wickframe_ws_subscriptions", Help: "Active subscriptions over all WebSocket connections."}),
		sent:          f.NewCounterVec(prometheus.CounterOpts{Name: "wickframe_ws_messages_sent_total", Help: "WebSocket messages sent, by message type."}, []string{"type"}),
		disconnects:   f.NewCounterVec(prometheus.CounterOpts{Name: "wickframe_ws_disconnects_total", Help: "WebSocket connections ended, by close code (1006 when one just dropped)."}, []string{"code"}),
	}
}

// ServeHTTP upgrades the request and serves the connection until the client
// leaves or the request's context ends, which closes it with 1001. A browser
// page from another origin is refused before the upgrade.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" && !slices.Contains(g.cfg.Origins, webaddr.Origin(origin)) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	// Added before the upgrade, while http.Server.Shutdown still waits for the
	// request, so it happens before Wait.
	g.conns.Add(1)
	defer g.conns.Done()
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{Protocol},
		// The Origin was checked above, against the configured origins rather
		// than the library's same-host rule, which refuses the Vite dev server.
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer c.CloseNow() //nolint:errcheck // the connection is done either way
	g.clients.Inc()
	defer g.clients.Dec()
	if c.Subprotocol() != Protocol {
		_ = c.Close(websocket.StatusPolicyViolation, "sub-protocol "+Protocol+" required")
		return
	}
	c.SetReadLimit(maxMessageSize)
	g.serve(r.Context(), c)
}

// ErrShutdown is the cause with which the server ends its requests' contexts
// when it shuts down, which closes WebSockets with 1001.
var ErrShutdown = errors.New("server shutting down")

// Recheck has every connection check SignedIn now, as when a user signs out
// or their password, role or sign-in factors change.
func (g *Gateway) Recheck() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := range g.live {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// Wait blocks until every connection has ended. http.Server.Shutdown does not
// wait for WebSockets, so call Wait after it.
func (g *Gateway) Wait() { g.conns.Wait() }

func (g *Gateway) serve(ctx context.Context, c *websocket.Conn) {
	// A Read whose context ends closes the connection without a close code, so
	// reads use a detached context and shutdown closes with 1001 here.
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(closed)
		_ = c.Close(websocket.StatusGoingAway, "server shutting down")
	})
	defer func() {
		if !stop() {
			<-closed
		}
	}()
	code := websocket.StatusAbnormalClosure
	var behind, signedOut atomic.Bool
	defer func() { // after the writers, which set behind and signedOut
		if behind.Load() {
			code = websocket.StatusTryAgainLater
		}
		if signedOut.Load() {
			code = websocket.StatusPolicyViolation
		}
		g.disconnects.WithLabelValues(strconv.Itoa(int(code))).Inc()
	}()
	conn, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var writers sync.WaitGroup
	defer writers.Wait()
	defer cancel()
	writers.Go(func() { keepalive(conn, c) })
	signOut := func() {
		signedOut.Store(true)
		_ = c.Close(websocket.StatusPolicyViolation, "signed out")
	}
	if g.cfg.SignedIn != nil {
		recheck := make(chan struct{}, 1)
		g.mu.Lock()
		g.live[recheck] = struct{}{}
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			delete(g.live, recheck)
			g.mu.Unlock()
		}()
		writers.Go(func() { g.watchSignIn(conn, recheck, signOut) })
	}

	subs := make(map[string]func()) // ends each active subscription
	defer func() { g.subscriptions.Sub(float64(len(subs))) }()
	fail := func(reason string) {
		code = websocket.StatusInternalError
		_ = c.Close(code, reason)
	}
	held := &heldInstruments{n: map[int32]int{}}
	tokens := newBucket(g.cfg.Clock, subscribeRate)
	for {
		_, data, err := c.Read(conn)
		if err != nil {
			if status := websocket.CloseStatus(err); status != -1 {
				code = status
			} else if errors.Is(context.Cause(ctx), ErrShutdown) {
				// Shutdown closed it with 1001, and the read ended before it saw the
				// client's reply, or without one. The request's context also ends
				// when a client drops, which is 1006.
				code = websocket.StatusGoingAway
			}
			return
		}
		var m clientMessage
		if err := json.Unmarshal(data, &m); err != nil {
			_ = g.send(conn, c, problem{"error", "", "", "invalid_message", "message is not valid JSON"})
			continue
		}
		reject := func(code, message string) { _ = g.send(conn, c, problem{"error", m.ID, m.Sub, code, message}) }
		switch m.Type {
		case "ping":
			_ = g.send(conn, c, pong{"pong", m.ID})
			continue
		case "subscribe", "unsubscribe":
		default:
			reject("invalid_message", "unknown message type "+m.Type)
			continue
		}
		if !tokens.take() {
			reject("rate_limited", "at most 20 subscribe or unsubscribe messages a second")
			continue
		}
		if m.Type == "unsubscribe" {
			end, ok := subs[m.Sub]
			if !ok {
				reject("invalid_message", "no subscription "+m.Sub)
				continue
			}
			end()
			delete(subs, m.Sub)
			g.subscriptions.Dec()
			continue
		}
		switch {
		case m.Channel != "candles" && m.Channel != "summary" && (m.Channel != "layout" || g.cfg.Layouts == nil) || m.Sub == "":
			reject("invalid_message", "only the candles, summary and layout channels are supported, with a sub id")
			continue
		case subs[m.Sub] != nil:
			reject("invalid_message", "subscription "+m.Sub+" already exists")
			continue
		case len(subs) >= maxSubscriptions:
			reject("rate_limited", "at most 200 subscriptions per connection")
			continue
		}
		if m.Channel == "layout" {
			end, err := g.subscribeLayout(conn, c, m, &writers, reject, signOut)
			if err != nil {
				fail("could not read who may see the layout")
				return
			}
			if end != nil {
				subs[m.Sub] = end
				g.subscriptions.Inc()
			}
			continue
		}
		if m.Channel == "summary" {
			end, err := g.subscribeSummary(conn, c, m, held, &writers, reject)
			if err != nil {
				fail("could not read the instrument catalogue")
				return
			}
			if end != nil {
				subs[m.Sub] = end
				g.subscriptions.Inc()
			}
			continue
		}
		in, err := g.instrument(conn, m.Instrument)
		if errors.Is(err, marketdata.ErrNotFound) {
			reject("unknown_instrument", "unknown instrument "+m.Instrument)
			continue
		}
		if err != nil {
			fail("could not read the instrument catalogue")
			return
		}
		tf, ok := marketdata.ParseTimeframe(m.TF)
		if !ok {
			reject("invalid_message", "unknown timeframe "+m.TF)
			continue
		}

		if len(m.Indicators) > maxIndicators {
			reject("limit_exceeded", "at most 10 indicators per subscription")
			continue
		}
		adj, ok := marketdata.ParseAdjustment(m.Adjust)
		if !ok {
			reject("invalid_message", "unknown adjustment "+m.Adjust)
			continue
		}
		// Acquired before the candle subscription, so each series has seen
		// every bar the client is sent.
		inds, err := g.acquireIndicators(conn, in, tf, adj, m.Indicators)
		if err != nil {
			reject("invalid_message", err.Error())
			continue
		}

		// Subscribed before reading the store, so a bar that closes or a gap
		// that is backfilled in between still reaches the client.
		topic := marketdata.CandleTopic(in.ID, tf)
		s := g.cfg.Hub.Subscribe(topic)
		backfills := g.cfg.Backfills.SubscribeLossless(topic)
		// Starts with the series' current state, if its stream has had one.
		statuses := g.cfg.Statuses.Subscribe(topic)
		closeSubs := func() {
			s.Close()
			backfills.Close()
			statuses.Close()
		}
		releaseCandles := g.cfg.Acquire(in, tf)
		release := sync.OnceFunc(func() {
			releaseCandles()
			for _, ind := range inds {
				ind.h.Release()
			}
		})
		subCtx, stopSub := context.WithCancel(conn)
		end := func() {
			stopSub()
			release()
		}
		last, err := g.cfg.LastClosedT(conn, in, tf)
		if err != nil {
			end()
			closeSubs()
			fail("could not read stored candles")
			return
		}
		if g.send(conn, c, subscribed{"subscribed", m.Sub, 0, last}) != nil {
			end()
			closeSubs()
			return
		}
		subs[m.Sub] = end
		g.subscriptions.Inc()
		writers.Go(func() {
			defer end()
			defer closeSubs()
			err := stream(subCtx, m.Sub, in.Source, s, backfills, statuses, inds, func(msg any) error { return g.send(conn, c, msg) })
			// A write that timed out has closed the connection already, as the
			// client's buffers are full, so it gets no close frame.
			if errors.Is(err, bus.ErrLagging) || errors.Is(err, context.DeadlineExceeded) {
				behind.Store(true)
				_ = c.Close(websocket.StatusTryAgainLater, "client fell behind")
			}
		})
	}
}

// stream sends a subscription's candles, each followed by its indicator
// values, its backfills and its source's status, until ctx ends or a send
// fails. One goroutine sends them all, so a value read before its series
// applied a gap is sent before the gap's backfilled message, which makes the
// client reload it.
func stream(ctx context.Context, sub, source string, candles *bus.Sub[marketdata.CandleUpdate], backfills *bus.Sub[marketdata.Gap],
	statuses *bus.Sub[marketdata.StreamState], inds []subIndicator, send func(any) error,
) error {
	var readers sync.WaitGroup
	defer readers.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	updates, gaps, states := make(chan marketdata.CandleUpdate), make(chan marketdata.Gap), make(chan marketdata.StreamState)
	errc := make(chan error, 3)
	readers.Go(func() { errc <- forward(ctx, candles, updates) })
	readers.Go(func() { errc <- forward(ctx, backfills, gaps) })
	readers.Go(func() { errc <- forward(ctx, statuses, states) })
	for seq := int64(1); ; {
		select {
		case err := <-errc:
			return err
		case u := <-updates:
			if err := send(newCandle(sub, seq, u)); err != nil {
				return err
			}
			seq++
			for _, ind := range inds {
				out, ok := ind.h.Value(ctx, u)
				if !ok {
					continue
				}
				if err := send(ind.message(sub, seq, u, out)); err != nil {
					return err
				}
				seq++
			}
		case gap := <-gaps:
			// Applied first, so the indicator series the client refetches
			// include the recovered bars. A failure is logged by the cache,
			// which also applies the gap itself.
			for _, ind := range inds {
				_ = ind.h.Backfilled(ctx, gap)
			}
			if err := send(backfilled{"backfilled", sub, gap.From, gap.To}); err != nil {
				return err
			}
		case st := <-states:
			if err := send(status{"status", sub, source, string(st)}); err != nil {
				return err
			}
		}
	}
}

func forward[T any](ctx context.Context, sub *bus.Sub[T], to chan<- T) error {
	for {
		v, err := sub.Next(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the caller only tests for ErrLagging
		}
		select {
		case to <- v:
		case <-ctx.Done():
			return nil
		}
	}
}

// watchSignIn signs the connection out once SignedIn says its session or
// token no longer lets it in. An error reading it keeps the connection.
func (g *Gateway) watchSignIn(ctx context.Context, recheck <-chan struct{}, signOut func()) {
	tick := time.NewTicker(recheckInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-recheck:
		}
		if ok, err := g.cfg.SignedIn(ctx); err == nil && !ok {
			signOut()
			return
		}
	}
}

// keepalive pings every pingInterval and drops the connection when a pong
// does not arrive within pongTimeout. Pongs are read by the read loop.
func keepalive(ctx context.Context, c *websocket.Conn) {
	for {
		timer := time.NewTimer(pingInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		pctx, cancel := context.WithTimeout(ctx, pongTimeout)
		err := c.Ping(pctx)
		cancel()
		if err != nil {
			_ = c.CloseNow()
			return
		}
	}
}

// bucket is a token bucket refilled with rate tokens a second, holding at
// most rate.
type bucket struct {
	clk    clock.Clock
	rate   float64
	tokens float64
	last   time.Time
}

func newBucket(clk clock.Clock, rate float64) *bucket {
	return &bucket{clk: clk, rate: rate, tokens: rate, last: clk.Now()}
}

func (b *bucket) take() bool {
	now := b.clk.Now()
	b.tokens = min(b.rate, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// subIndicator is an indicator listed on a subscription.
type subIndicator struct {
	key string
	h   *cache.Handle
}

// acquireIndicators holds the series of specs, or none and an error naming
// the spec that is invalid.
func (g *Gateway) acquireIndicators(ctx context.Context, in marketdata.Instrument, tf marketdata.Timeframe, adj marketdata.Adjustment, specs []indicatorSpec) ([]subIndicator, error) {
	inds := make([]subIndicator, 0, len(specs))
	fail := func(err error) ([]subIndicator, error) {
		for _, ind := range inds {
			ind.h.Release()
		}
		return nil, err
	}
	for _, spec := range specs {
		if spec.Key == "" || slices.ContainsFunc(inds, func(ind subIndicator) bool { return ind.key == spec.Key }) {
			return fail(errors.New("each indicator needs a unique key"))
		}
		h, err := g.cfg.Indicators.Acquire(ctx, in, tf, adj, spec.ID, spec.Params)
		if err != nil {
			return fail(fmt.Errorf("indicator %s: %w", spec.Key, err))
		}
		inds = append(inds, subIndicator{spec.Key, h})
	}
	return inds, nil
}

func (ind subIndicator) message(sub string, seq int64, u marketdata.CandleUpdate, out indicator.Output) indicatorMessage {
	values := make(map[string]*float64)
	for i, o := range ind.h.Descriptor().Outputs {
		values[o.ID] = nil
		if v := out[i]; !math.IsNaN(v) {
			values[o.ID] = &v
		}
	}
	return indicatorMessage{"indicator", sub, seq, ind.key, u.T, values, state(u)}
}

func (g *Gateway) instrument(ctx context.Context, key string) (marketdata.Instrument, error) {
	source, symbol, ok := marketdata.ParseInstrumentKey(key)
	if !ok {
		return marketdata.Instrument{}, marketdata.ErrNotFound
	}
	return g.cfg.Instruments.Instrument(ctx, source, symbol)
}

func (g *Gateway) send(ctx context.Context, c *websocket.Conn, msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err //nolint:wrapcheck // our own message types always marshal
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		return err //nolint:wrapcheck // callers only stop on it
	}
	// Every message type's first field is its type.
	typ, _, _ := bytes.Cut(bytes.TrimPrefix(b, []byte(`{"type":"`)), []byte(`"`))
	g.sent.WithLabelValues(string(typ)).Inc()
	return nil
}

type clientMessage struct {
	Type        string          `json:"type"`
	ID          string          `json:"id"`
	Sub         string          `json:"sub"`
	Channel     string          `json:"channel"`
	Instrument  string          `json:"instrument"`
	Instruments []string        `json:"instruments"`
	TF          string          `json:"tf"`
	Indicators  []indicatorSpec `json:"indicators"`
	// Adjust is how the indicators' bars are adjusted for corporate
	// actions: raw, the default, split or split_div. Candles are sent raw,
	// as bars since the last ex-date read the same either way.
	Adjust string `json:"adjust"`
	Layout string `json:"layout"`
}

type indicatorSpec struct {
	Key    string         `json:"key"`
	ID     string         `json:"id"`
	Params map[string]any `json:"params"`
}

type subscribed struct {
	Type        string `json:"type"`
	Sub         string `json:"sub"`
	Seq         int64  `json:"seq"`
	LastClosedT int64  `json:"lastClosedT"`
}

type candle struct {
	Type  string  `json:"type"`
	Sub   string  `json:"sub"`
	Seq   int64   `json:"seq"`
	T     int64   `json:"t"`
	O     float64 `json:"o"`
	H     float64 `json:"h"`
	L     float64 `json:"l"`
	C     float64 `json:"c"`
	V     float64 `json:"v"`
	State string  `json:"state"`
	Rev   int16   `json:"rev"`
}

func newCandle(sub string, seq int64, u marketdata.CandleUpdate) candle {
	return candle{"candle", sub, seq, u.T, u.O, u.H, u.L, u.C, u.V, state(u), u.Rev}
}

func state(u marketdata.CandleUpdate) string {
	if u.Closed {
		return "closed"
	}
	return "forming"
}

type indicatorMessage struct {
	Type string `json:"type"`
	Sub  string `json:"sub"`
	Seq  int64  `json:"seq"`
	Key  string `json:"key"`
	T    int64  `json:"t"`
	// Values holds each output, null where it is not valid.
	Values map[string]*float64 `json:"values"`
	State  string              `json:"state"`
}

type backfilled struct {
	Type string `json:"type"`
	Sub  string `json:"sub"`
	From int64  `json:"from"`
	To   int64  `json:"to"`
}

type status struct {
	Type   string `json:"type"`
	Sub    string `json:"sub"`
	Source string `json:"source"`
	State  string `json:"state"`
}

type pong struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
}

type problem struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Sub     string `json:"sub,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}
