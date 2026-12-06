// SPDX-License-Identifier: AGPL-3.0-only

package kraken

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

const (
	// Kraken sends a heartbeat about once a second once a subscription
	// succeeds, so 10 s is ten missed: well inside NFR-REL-02's 30 s.
	silenceTimeout = 10 * time.Second
	// Cloudflare bans an IP that reconnects too often for 10 minutes.
	connectionBan = 10 * time.Minute
)

// Stream implements marketdata.Connector for 1m series. It uses one
// connection, and applies each set from changes to it with subscribe and
// unsubscribe requests. The ohlc channel sends a bar's running values on each trade
// and never marks it closed, so a bar closes when the next one opens: the
// last bar of a series stays forming until a trade opens another.
func (c *Connector) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	if err := checkSubs(subs); err != nil {
		return fmt.Errorf("kraken stream: %w", err)
	}
	if err := c.dials.Reserve(ctx, 1); err != nil {
		return fmt.Errorf("kraken stream: %w", err)
	}
	conn, res, err := websocket.Dial(ctx, c.stream, nil) //nolint:bodyclose // closed by the library
	if err != nil {
		if res != nil && (res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusForbidden) {
			c.dials.Ban(connectionBan)
		}
		return fmt.Errorf("kraken stream: %w", err)
	}
	defer conn.CloseNow() //nolint:errcheck // the stream is over either way
	conn.SetReadLimit(1 << 20)

	// The writer subscribes while the read loop runs, and ends it if it fails.
	rctx, cancel := context.WithCancelCause(ctx)
	routes := map[marketdata.StreamSub]*marketdata.CandleUpdate{} // the forming bar of each, once seen
	var mu sync.Mutex                                             // guards routes
	for _, s := range subs {
		routes[s] = nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := manage(rctx, conn, subs, routes, &mu, changes); err != nil {
			cancel(err)
		}
	}()
	defer func() { <-done }()
	defer cancel(nil)

	for {
		readCtx, stop := context.WithTimeout(rctx, c.silence)
		_, data, err := conn.Read(readCtx)
		stop()
		if err != nil {
			if cause := context.Cause(rctx); cause != nil {
				err = cause
			}
			return fmt.Errorf("kraken stream: %w", err)
		}
		var msg message
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("kraken stream: %w", err)
		}
		if msg.Success != nil && !*msg.Success {
			return fmt.Errorf("kraken stream: %s: %s", strings.TrimSpace(msg.Method+" "+msg.Symbol), msg.Error)
		}
		if msg.Channel != "ohlc" || msg.Type != "update" {
			continue
		}
		for _, b := range msg.Data {
			if err := route(b, routes, &mu, sink); err != nil {
				return fmt.Errorf("kraken stream %s: %w", b.Symbol, err)
			}
		}
	}
}

// route sends a bar's update, after closing the bar before it.
func route(b bar, routes map[marketdata.StreamSub]*marketdata.CandleUpdate, mu *sync.Mutex, sink marketdata.StreamSink) error {
	if b.Trades == 0 {
		return nil // a pair without trades shows a zero bar
	}
	if b.Interval != 1 {
		return fmt.Errorf("interval %d, want 1", b.Interval)
	}
	sub := marketdata.StreamSub{Symbol: b.Symbol, TF: marketdata.TF1m}
	t, err := time.Parse(time.RFC3339Nano, b.Begin)
	if err != nil {
		return err //nolint:wrapcheck // time names the value
	}
	u := marketdata.CandleUpdate{Sub: sub, T: t.UnixMilli(), O: b.Open, H: b.High, L: b.Low, C: b.Close, V: b.Volume}
	mu.Lock()
	prev, ok := routes[sub]
	if ok && (prev == nil || prev.T <= u.T) {
		routes[sub] = &u
	}
	mu.Unlock()
	switch {
	case !ok || prev != nil && prev.T > u.T:
		return nil
	case prev != nil && prev.T < u.T:
		closed := *prev
		closed.Closed = true
		sink.Candle(closed)
	}
	sink.Candle(u)
	return nil
}

func checkSubs(subs []marketdata.StreamSub) error {
	for _, s := range subs {
		if s.TF != marketdata.TF1m {
			return fmt.Errorf("timeframe %v is not streamed", s.TF)
		}
	}
	return nil
}

// manage subscribes to subs, then applies each set from changes. A series
// joins routes before it is subscribed and leaves after it is unsubscribed.
func manage(ctx context.Context, conn *websocket.Conn, subs []marketdata.StreamSub, routes map[marketdata.StreamSub]*marketdata.CandleUpdate, mu *sync.Mutex, changes <-chan []marketdata.StreamSub) error {
	w := &requests{conn: conn}
	if err := w.send(ctx, "subscribe", subs); err != nil {
		return err
	}
	for {
		var subs []marketdata.StreamSub
		var ok bool
		select {
		case <-ctx.Done():
			return nil
		case subs, ok = <-changes:
			if !ok {
				return nil
			}
		}
		if err := checkSubs(subs); err != nil {
			return err
		}
		mu.Lock()
		var added, removed []marketdata.StreamSub
		for _, s := range subs {
			if _, ok := routes[s]; !ok {
				added = append(added, s)
				routes[s] = nil
			}
		}
		for s := range routes {
			if !slices.Contains(subs, s) {
				removed = append(removed, s)
			}
		}
		mu.Unlock()
		if err := w.send(ctx, "unsubscribe", removed); err != nil {
			return err
		}
		if err := w.send(ctx, "subscribe", added); err != nil {
			return err
		}
		mu.Lock()
		for _, s := range removed {
			delete(routes, s)
		}
		mu.Unlock()
	}
}

// requests sends subscribe and unsubscribe requests.
type requests struct {
	conn *websocket.Conn
	id   int
}

func (w *requests) send(ctx context.Context, method string, subs []marketdata.StreamSub) error {
	if len(subs) == 0 {
		return nil
	}
	symbols := make([]string, len(subs))
	for i, s := range subs {
		symbols[i] = s.Symbol
	}
	slices.Sort(symbols)
	w.id++
	p := params{Channel: "ohlc", Symbol: symbols, Interval: 1}
	if method == "subscribe" {
		p.Snapshot = new(false) // the bars before the stream are History's
	}
	msg, err := json.Marshal(request{Method: method, ReqID: w.id, Params: p})
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if err := w.conn.Write(ctx, websocket.MessageText, msg); err != nil && ctx.Err() == nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

type request struct {
	Method string `json:"method"`
	Params params `json:"params"`
	ReqID  int    `json:"req_id"`
}

type params struct {
	Channel  string   `json:"channel"`
	Symbol   []string `json:"symbol"`
	Interval int      `json:"interval"`
	Snapshot *bool    `json:"snapshot,omitempty"`
}

// message is an ohlc update, a heartbeat, or the answer to a request.
type message struct {
	Channel string `json:"channel"`
	Type    string `json:"type"`
	Data    []bar  `json:"data"`
	Method  string `json:"method"`
	Success *bool  `json:"success"`
	Error   string `json:"error"`
	Symbol  string `json:"symbol"`
}

type bar struct {
	Symbol   string  `json:"symbol"`
	Open     float64 `json:"open"`
	High     float64 `json:"high"`
	Low      float64 `json:"low"`
	Close    float64 `json:"close"`
	Volume   float64 `json:"volume"`
	Trades   int     `json:"trades"`
	Begin    string  `json:"interval_begin"`
	Interval int     `json:"interval"`
}
