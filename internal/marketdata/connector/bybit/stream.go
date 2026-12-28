// SPDX-License-Identifier: AGPL-3.0-only

package bybit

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
	// Klines may be pushed only once a minute, so the client pings and counts
	// each pong as a message: 25 s without one is inside NFR-REL-02's 30 s.
	silenceTimeout = 25 * time.Second
	pingEvery      = 10 * time.Second
	// Spot takes at most 10 topics a subscribe message.
	subscribeBatch = 10
	subscribePace  = 100 * time.Millisecond
)

// Stream implements marketdata.Connector. It uses one connection to the
// source's market, and applies each set from changes to it with subscribe
// and unsubscribe messages.
func (c *Connector) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	routes, err := topics(subs)
	if err != nil {
		return fmt.Errorf("bybit stream: %w", err)
	}
	if err := c.dials.Reserve(ctx, 1); err != nil {
		return fmt.Errorf("bybit stream: %w", err)
	}
	conn, _, err := websocket.Dial(ctx, c.stream+"/"+c.market, nil) //nolint:bodyclose // closed by the library on success
	if err != nil {
		return fmt.Errorf("bybit stream: %w", err)
	}
	defer conn.CloseNow() //nolint:errcheck // the stream is over either way
	conn.SetReadLimit(1 << 20)

	// The writer subscribes and pings while the read loop runs; it ends the
	// read loop if it fails.
	rctx, cancel := context.WithCancelCause(ctx)
	var mu sync.Mutex // guards routes
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := manage(rctx, conn, routes, &mu, changes, c.ping); err != nil {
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
			return fmt.Errorf("bybit stream: %w", err)
		}
		var msg streamMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("bybit stream: %w", err)
		}
		if msg.Op == "subscribe" && !msg.Success {
			return fmt.Errorf("bybit stream: subscribe: %s", msg.RetMsg)
		}
		mu.Lock()
		sub, ok := routes[msg.Topic]
		mu.Unlock()
		if !ok {
			continue
		}
		for _, k := range msg.Data {
			u, err := k.update(sub)
			if err != nil {
				return fmt.Errorf("bybit stream %s: %w", msg.Topic, err)
			}
			sink.Candle(u)
		}
	}
}

// topics maps the kline topic of each sub to it.
func topics(subs []marketdata.StreamSub) (map[string]marketdata.StreamSub, error) {
	if len(subs) > limits.MaxStreamsPerConnection {
		return nil, fmt.Errorf("%d subscriptions, at most %d per connection", len(subs), limits.MaxStreamsPerConnection)
	}
	names := make(map[string]marketdata.StreamSub, len(subs))
	for _, s := range subs {
		interval, ok := intervals[s.TF]
		if !ok {
			return nil, fmt.Errorf("timeframe %v is not available", s.TF)
		}
		names["kline."+interval+"."+s.Symbol] = s
	}
	return names, nil
}

// manage subscribes to routes' topics, applies each set from changes and
// pings. A topic joins routes before it is subscribed and leaves after it is
// unsubscribed, so no message for a subscribed topic is dropped.
func manage(ctx context.Context, conn *websocket.Conn, routes map[string]marketdata.StreamSub, mu *sync.Mutex, changes <-chan []marketdata.StreamSub, every time.Duration) error {
	w := &requests{conn: conn}
	if err := w.send(ctx, "subscribe", slices.Sorted(maps.Keys(routes))); err != nil {
		return err
	}
	ping := time.NewTicker(every)
	defer ping.Stop()
	for {
		var subs []marketdata.StreamSub
		select {
		case <-ctx.Done():
			return nil
		case <-ping.C:
			if err := w.write(ctx, request{Op: "ping"}); err != nil {
				return err
			}
			continue
		case s, ok := <-changes:
			if !ok {
				changes = nil
				continue
			}
			subs = s
		}
		want, err := topics(subs)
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
		if err := w.send(ctx, "unsubscribe", removed); err != nil {
			return err
		}
		if err := w.send(ctx, "subscribe", added); err != nil {
			return err
		}
		mu.Lock()
		for _, name := range removed {
			delete(routes, name)
		}
		mu.Unlock()
	}
}

// requests sends subscribe and unsubscribe messages of at most subscribeBatch
// topics, one per subscribePace.
type requests struct {
	conn *websocket.Conn
	sent bool
}

func (w *requests) send(ctx context.Context, op string, names []string) error {
	for start := 0; start < len(names); start += subscribeBatch {
		if w.sent {
			timer := time.NewTimer(subscribePace)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
		w.sent = true
		if err := w.write(ctx, request{Op: op, Args: names[start:min(start+subscribeBatch, len(names))]}); err != nil {
			return err
		}
	}
	return nil
}

func (w *requests) write(ctx context.Context, r request) error {
	msg, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("%s: %w", r.Op, err)
	}
	if err := w.conn.Write(ctx, websocket.MessageText, msg); err != nil && ctx.Err() == nil {
		return fmt.Errorf("%s: %w", strings.ToLower(r.Op), err)
	}
	return nil
}

type request struct {
	Op   string   `json:"op"`
	Args []string `json:"args,omitempty"`
}

// streamMessage is a kline push, or the answer to a subscribe or ping.
type streamMessage struct {
	Op      string        `json:"op"`
	Success bool          `json:"success"`
	RetMsg  string        `json:"ret_msg"`
	Topic   string        `json:"topic"`
	Data    []klineUpdate `json:"data"`
}

type klineUpdate struct {
	Start   int64  `json:"start"`
	Open    string `json:"open"`
	High    string `json:"high"`
	Low     string `json:"low"`
	Close   string `json:"close"`
	Volume  string `json:"volume"`
	Confirm bool   `json:"confirm"`
}

func (k klineUpdate) update(sub marketdata.StreamSub) (marketdata.CandleUpdate, error) {
	u := marketdata.CandleUpdate{Sub: sub, T: k.Start, Closed: k.Confirm}
	err := parseDecimals([]string{k.Open, k.High, k.Low, k.Close, k.Volume}, &u.O, &u.H, &u.L, &u.C, &u.V)
	return u, err
}
