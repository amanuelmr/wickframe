// SPDX-License-Identifier: AGPL-3.0-only

package binance

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

const (
	// Kline streams push every 2 s, so 10 s is five missed pushes: a dead
	// stream is caught well inside NFR-REL-02's 30 s.
	silenceTimeout = 10 * time.Second
	subscribeBatch = 200 // stream names per SUBSCRIBE message
	// Binance allows 5 incoming messages a second, pongs included.
	subscribePace = 250 * time.Millisecond
)

// Stream implements marketdata.Connector. It uses one connection, and applies
// each set from changes to it with SUBSCRIBE and UNSUBSCRIBE messages.
func (c *Connector) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	routes, err := streamNames(subs)
	if err != nil {
		return fmt.Errorf("binance stream: %w", err)
	}
	if err := c.dials.Reserve(ctx, 1); err != nil {
		return fmt.Errorf("binance stream: %w", err)
	}
	conn, _, err := websocket.Dial(ctx, c.stream+"/stream", nil) //nolint:bodyclose // closed by the library on success
	if err != nil {
		return fmt.Errorf("binance stream: %w", err)
	}
	defer conn.CloseNow() //nolint:errcheck // the stream is over either way
	conn.SetReadLimit(1 << 20)

	// The writer subscribes while the read loop runs, so pings are answered
	// while it paces its messages; it ends the read loop if it fails.
	rctx, cancel := context.WithCancelCause(ctx)
	var mu sync.Mutex // guards routes
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := manage(rctx, conn, routes, &mu, changes); err != nil {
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
			return fmt.Errorf("binance stream: %w", err)
		}
		var msg streamMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("binance stream: %w", err)
		}
		if msg.Error != nil {
			return fmt.Errorf("binance stream: request %d: %s (code %d)", msg.ID, msg.Error.Msg, msg.Error.Code)
		}
		mu.Lock()
		sub, ok := routes[msg.Stream]
		mu.Unlock()
		if !ok || msg.Data.Event != "kline" {
			continue
		}
		u, err := msg.Data.K.update(sub)
		if err != nil {
			return fmt.Errorf("binance stream %s: %w", msg.Stream, err)
		}
		sink.Candle(u)
	}
}

// streamNames maps the stream name of each sub to it.
func streamNames(subs []marketdata.StreamSub) (map[string]marketdata.StreamSub, error) {
	if len(subs) > limits.MaxStreamsPerConnection {
		return nil, fmt.Errorf("%d subscriptions, at most %d per connection", len(subs), limits.MaxStreamsPerConnection)
	}
	names := make(map[string]marketdata.StreamSub, len(subs))
	for _, s := range subs {
		interval, ok := intervals[s.TF]
		if !ok {
			return nil, fmt.Errorf("timeframe %v is not available", s.TF)
		}
		names[strings.ToLower(s.Symbol)+"@kline_"+interval] = s
	}
	return names, nil
}

// manage subscribes to routes' streams, then applies each set from changes.
// A stream joins routes before it is subscribed and leaves after it is
// unsubscribed, so no message for a subscribed stream is dropped.
func manage(ctx context.Context, conn *websocket.Conn, routes map[string]marketdata.StreamSub, mu *sync.Mutex, changes <-chan []marketdata.StreamSub) error {
	w := &requests{conn: conn}
	if err := w.send(ctx, "SUBSCRIBE", slices.Sorted(maps.Keys(routes))); err != nil {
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
		want, err := streamNames(subs)
		if err != nil {
			return err
		}
		mu.Lock()
		var added, removed []string
		for name, s := range want {
			if _, ok := routes[name]; !ok {
				added = append(added, name)
				routes[name] = s
			}
		}
		for name := range routes {
			if _, ok := want[name]; !ok {
				removed = append(removed, name)
			}
		}
		mu.Unlock()
		slices.Sort(added)
		slices.Sort(removed)
		if err := w.send(ctx, "UNSUBSCRIBE", removed); err != nil {
			return err
		}
		if err := w.send(ctx, "SUBSCRIBE", added); err != nil {
			return err
		}
		mu.Lock()
		for _, name := range removed {
			delete(routes, name)
		}
		mu.Unlock()
	}
}

// requests sends SUBSCRIBE and UNSUBSCRIBE messages, at most subscribeBatch
// names each and one per subscribePace.
type requests struct {
	conn *websocket.Conn
	id   int
}

func (w *requests) send(ctx context.Context, method string, names []string) error {
	for start := 0; start < len(names); start += subscribeBatch {
		if w.id > 0 {
			timer := time.NewTimer(subscribePace)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
		w.id++
		msg, err := json.Marshal(subscribeMessage{
			Method: method, Params: names[start:min(start+subscribeBatch, len(names))], ID: w.id,
		})
		if err != nil {
			return fmt.Errorf("%s: %w", strings.ToLower(method), err)
		}
		if err := w.conn.Write(ctx, websocket.MessageText, msg); err != nil && ctx.Err() == nil {
			return fmt.Errorf("%s: %w", strings.ToLower(method), err)
		}
	}
	return nil
}

type subscribeMessage struct {
	Method string   `json:"method"`
	Params []string `json:"params"`
	ID     int      `json:"id"`
}

// streamMessage is a combined-stream message carrying a kline event, or the
// answer to a SUBSCRIBE.
type streamMessage struct {
	ID    int `json:"id"`
	Error *struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	} `json:"error"`
	Stream string `json:"stream"`
	Data   struct {
		Event string      `json:"e"`
		K     klineUpdate `json:"k"`
	} `json:"data"`
}
type klineUpdate struct {
	T      int64  `json:"t"`
	O      string `json:"o"`
	H      string `json:"h"`
	L      string `json:"l"`
	C      string `json:"c"`
	V      string `json:"v"`
	Closed bool   `json:"x"`
}

func (k klineUpdate) update(sub marketdata.StreamSub) (marketdata.CandleUpdate, error) {
	u := marketdata.CandleUpdate{Sub: sub, T: k.T, Closed: k.Closed}
	err := parseDecimals([]string{k.O, k.H, k.L, k.C, k.V}, &u.O, &u.H, &u.L, &u.C, &u.V)
	return u, err
}
