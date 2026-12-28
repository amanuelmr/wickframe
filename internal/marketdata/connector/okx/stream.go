// SPDX-License-Identifier: AGPL-3.0-only

package okx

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
	// OKX closes a connection after 30 s without a push and answers the text
	// "ping" with "pong", so the client pings and counts each pong as a
	// message: 25 s without one is inside NFR-REL-02's 30 s.
	silenceTimeout = 25 * time.Second
	pingEvery      = 10 * time.Second
)

// Stream implements marketdata.Connector. It uses one connection to the
// business endpoint, which carries the candle channels, and applies each set
// from changes to it with one unsubscribe and one subscribe message.
func (c *Connector) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	routes, err := channels(subs)
	if err != nil {
		return fmt.Errorf("okx stream: %w", err)
	}
	if err := c.dials.Reserve(ctx, 1); err != nil {
		return fmt.Errorf("okx stream: %w", err)
	}
	conn, _, err := websocket.Dial(ctx, c.stream, nil) //nolint:bodyclose // closed by the library on success
	if err != nil {
		return fmt.Errorf("okx stream: %w", err)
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
			return fmt.Errorf("okx stream: %w", err)
		}
		if string(data) == "pong" {
			continue
		}
		var msg streamMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("okx stream: %w", err)
		}
		if msg.Event == "error" {
			return fmt.Errorf("okx stream: %s (code %s)", msg.Msg, msg.Code)
		}
		mu.Lock()
		sub, ok := routes[msg.Arg]
		mu.Unlock()
		if !ok {
			continue
		}
		for _, k := range msg.Data {
			sink.Candle(k.update(sub, strings.HasSuffix(sub.Symbol, "-SWAP")))
		}
	}
}

// channel names one candle series on the business endpoint.
type channel struct {
	Channel string `json:"channel"`
	InstID  string `json:"instId"`
}

// channels maps the channel of each sub to it.
func channels(subs []marketdata.StreamSub) (map[channel]marketdata.StreamSub, error) {
	if len(subs) > limits.MaxStreamsPerConnection {
		return nil, fmt.Errorf("%d subscriptions, at most %d per connection", len(subs), limits.MaxStreamsPerConnection)
	}
	out := make(map[channel]marketdata.StreamSub, len(subs))
	for _, s := range subs {
		bar, ok := bars[s.TF]
		if !ok {
			return nil, fmt.Errorf("timeframe %v is not available", s.TF)
		}
		out[channel{"candle" + bar, s.Symbol}] = s
	}
	return out, nil
}

// manage subscribes to routes' channels, applies each set from changes and
// pings. A channel joins routes before it is subscribed and leaves after it
// is unsubscribed, so no message for a subscribed channel is dropped.
func manage(ctx context.Context, conn *websocket.Conn, routes map[channel]marketdata.StreamSub, mu *sync.Mutex, changes <-chan []marketdata.StreamSub, every time.Duration) error {
	if err := send(ctx, conn, "subscribe", sorted(slices.Collect(maps.Keys(routes)))); err != nil {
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
			if err := conn.Write(ctx, websocket.MessageText, []byte("ping")); err != nil && ctx.Err() == nil {
				return fmt.Errorf("ping: %w", err)
			}
			continue
		case s, ok := <-changes:
			if !ok {
				changes = nil
				continue
			}
			subs = s
		}
		want, err := channels(subs)
		if err != nil {
			return err
		}
		mu.Lock()
		var added, removed []channel
		for ch, s := range want {
			if _, ok := routes[ch]; !ok {
				added = append(added, ch)
				routes[ch] = s
			}
		}
		for ch := range routes {
			if _, ok := want[ch]; !ok {
				removed = append(removed, ch)
			}
		}
		mu.Unlock()
		if err := send(ctx, conn, "unsubscribe", sorted(removed)); err != nil {
			return err
		}
		if err := send(ctx, conn, "subscribe", sorted(added)); err != nil {
			return err
		}
		mu.Lock()
		for _, ch := range removed {
			delete(routes, ch)
		}
		mu.Unlock()
	}
}

func sorted(chs []channel) []channel {
	slices.SortFunc(chs, func(a, b channel) int {
		return strings.Compare(a.Channel+" "+a.InstID, b.Channel+" "+b.InstID)
	})
	return chs
}

// send writes one subscribe or unsubscribe message; OKX allows 480 of them
// an hour on a connection, so a change never takes more than two.
func send(ctx context.Context, conn *websocket.Conn, op string, args []channel) error {
	if len(args) == 0 {
		return nil
	}
	msg, err := json.Marshal(struct {
		Op   string    `json:"op"`
		Args []channel `json:"args"`
	}{op, args})
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil && ctx.Err() == nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}

// streamMessage is a candle push, or an event answering a request.
type streamMessage struct {
	Event string   `json:"event"`
	Code  string   `json:"code"`
	Msg   string   `json:"msg"`
	Arg   channel  `json:"arg"`
	Data  []candle `json:"data"`
}

func (k candle) update(sub marketdata.StreamSub, swap bool) marketdata.CandleUpdate {
	c := k.candle(sub.TF, swap)
	return marketdata.CandleUpdate{Sub: sub, T: c.T, O: c.O, H: c.H, L: c.L, C: c.C, V: c.V, Closed: k.closed}
}
