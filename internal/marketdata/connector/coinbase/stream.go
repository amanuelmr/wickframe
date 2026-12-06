// SPDX-License-Identifier: AGPL-3.0-only

package coinbase

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
)

const (
	// Heartbeats come every second, so 10 s is ten missed: well inside
	// NFR-REL-02's 30 s.
	silenceTimeout = 10 * time.Second
	// grace absorbs trades that reach the stream after the heartbeat that
	// passes their minute's end (04-market-data §5.2).
	grace          = 2 * time.Second
	subscribeBatch = 100 // product IDs per subscribe message
	// Coinbase allows 8 unauthenticated messages a second per IP.
	subscribePace = 250 * time.Millisecond
)

// Stream implements marketdata.Connector for 1m series, which it builds from
// the market_trades channel: the candles channel has only 5-minute candles,
// and updates them about every 10 s, too seldom to close one with its last
// trades. A minute is sent only when the stream has seen it from its start,
// and closes when a heartbeat's time passes its end plus a grace period, or
// a later trade arrives. A gap in the connection's sequence numbers ends the
// stream, so the core backfills what it missed.
func (c *Connector) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	if err := checkSubs(subs); err != nil {
		return fmt.Errorf("coinbase stream: %w", err)
	}
	if err := c.dials.Reserve(ctx, 1); err != nil {
		return fmt.Errorf("coinbase stream: %w", err)
	}
	conn, _, err := websocket.Dial(ctx, c.stream, nil) //nolint:bodyclose // closed by the library
	if err != nil {
		return fmt.Errorf("coinbase stream: %w", err)
	}
	defer conn.CloseNow() //nolint:errcheck // the stream is over either way
	conn.SetReadLimit(4 << 20)

	// The writer subscribes while the read loop runs, and ends it if it fails.
	rctx, cancel := context.WithCancelCause(ctx)
	bars := map[string]*minute{} // by product ID
	var mu sync.Mutex            // guards bars
	for _, s := range subs {
		bars[s.Symbol] = &minute{sub: s}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := manage(rctx, conn, subs, bars, &mu, changes); err != nil {
			cancel(err)
		}
	}()
	defer func() { <-done }()
	defer cancel(nil)

	seq := int64(-1)
	for {
		readCtx, stop := context.WithTimeout(rctx, c.silence)
		_, data, err := conn.Read(readCtx)
		stop()
		if err != nil {
			if cause := context.Cause(rctx); cause != nil {
				err = cause
			}
			return fmt.Errorf("coinbase stream: %w", err)
		}
		var msg message
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("coinbase stream: %w", err)
		}
		if msg.Type == "error" {
			return fmt.Errorf("coinbase stream: %s", msg.Message)
		}
		if seq >= 0 && msg.Seq != seq+1 {
			return fmt.Errorf("coinbase stream: message %d after %d: messages were lost", msg.Seq, seq)
		}
		seq = msg.Seq
		mu.Lock()
		err = handle(msg, bars, sink)
		mu.Unlock()
		if err != nil {
			return fmt.Errorf("coinbase stream: %w", err)
		}
	}
}

// handle applies a message to the bars it touches. It is called with their
// lock held.
func handle(msg message, bars map[string]*minute, sink marketdata.StreamSink) error {
	switch msg.Channel {
	case "heartbeats":
		for _, e := range msg.Events {
			now, err := heartbeatTime(e.CurrentTime)
			if err != nil {
				return err
			}
			for _, id := range slices.Sorted(maps.Keys(bars)) {
				if b := bars[id]; b.forming && now >= b.bar.T+time.Minute.Milliseconds()+grace.Milliseconds() {
					b.close(sink)
				}
			}
		}
	case "market_trades":
		touched := map[*minute]bool{}
		for _, e := range msg.Events {
			trades := make([]trade, 0, len(e.Trades))
			for _, tr := range e.Trades {
				t, err := tr.parse()
				if err != nil {
					return err
				}
				trades = append(trades, t)
			}
			// Trades come newest first, and many share a time.
			slices.SortFunc(trades, func(a, b trade) int { return cmp.Compare(a.id, b.id) })
			if e.Type == "snapshot" {
				// The stream has every trade since the snapshot's oldest.
				since, err := time.Parse(time.RFC3339Nano, msg.Timestamp)
				if err != nil {
					return fmt.Errorf("message time: %w", err)
				}
				for id, b := range bars {
					if b.since != 0 {
						continue // subscribed before
					}
					b.since = since.UnixMilli()
					if first := slices.IndexFunc(trades, func(t trade) bool { return t.product == id }); first >= 0 {
						b.since = trades[first].t
					}
				}
			}
			for _, t := range trades {
				if b := bars[t.product]; b != nil && b.since > 0 {
					b.add(t, sink)
					touched[b] = true
				}
			}
		}
		for b := range touched {
			if b.forming && b.whole {
				sink.Candle(b.bar)
			}
		}
	}
	return nil
}

// minute is a product's 1m bar so far.
type minute struct {
	sub     marketdata.StreamSub
	since   int64 // time of the first trade the stream has, or 0
	bar     marketdata.CandleUpdate
	forming bool // whether bar is open
	whole   bool // whether the stream had the bar's trades from its start
	closed  int64
}

func (b *minute) add(t trade, sink marketdata.StreamSink) {
	open := t.t - t.t%time.Minute.Milliseconds()
	if b.forming && open > b.bar.T {
		b.close(sink)
	}
	switch {
	case open <= b.closed || b.forming && open < b.bar.T:
		return // late for a bar already closed
	case !b.forming:
		b.bar = marketdata.CandleUpdate{Sub: b.sub, T: open, O: t.price, H: t.price, L: t.price, C: t.price, V: t.size}
		b.forming, b.whole = true, b.since < open
	default:
		b.bar.H, b.bar.L, b.bar.C, b.bar.V = max(b.bar.H, t.price), min(b.bar.L, t.price), t.price, b.bar.V+t.size
	}
}

func (b *minute) close(sink marketdata.StreamSink) {
	if b.whole {
		closed := b.bar
		closed.Closed = true
		sink.Candle(closed)
	}
	b.forming, b.closed = false, b.bar.T
}

// heartbeatTime parses a heartbeat's current_time, which is Go's time.String
// format, such as "2026-12-06 14:11:22.366308397 +0000 UTC m=+11166.285437730".
func heartbeatTime(s string) (int64, error) {
	s, _, _ = strings.Cut(s, " m=")
	t, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", s)
	if err != nil {
		return 0, fmt.Errorf("heartbeat time: %w", err)
	}
	return t.UnixMilli(), nil
}

func checkSubs(subs []marketdata.StreamSub) error {
	for _, s := range subs {
		if s.TF != marketdata.TF1m {
			return fmt.Errorf("timeframe %v is not streamed", s.TF)
		}
	}
	return nil
}

// manage subscribes to the heartbeats and to subs' trades, then applies each
// set from changes. A product joins bars before it is subscribed and leaves
// after it is unsubscribed.
func manage(ctx context.Context, conn *websocket.Conn, subs []marketdata.StreamSub, bars map[string]*minute, mu *sync.Mutex, changes <-chan []marketdata.StreamSub) error {
	w := &requests{conn: conn}
	if err := w.send(ctx, map[string]any{"type": "subscribe", "channel": "heartbeats"}); err != nil {
		return err
	}
	if err := w.trades(ctx, "subscribe", symbols(subs)); err != nil {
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
		want := symbols(subs)
		mu.Lock()
		var added, removed []string
		for _, s := range subs {
			if bars[s.Symbol] == nil {
				added = append(added, s.Symbol)
				bars[s.Symbol] = &minute{sub: s}
			}
		}
		for id := range bars {
			if !slices.Contains(want, id) {
				removed = append(removed, id)
			}
		}
		mu.Unlock()
		slices.Sort(added)
		slices.Sort(removed)
		if err := w.trades(ctx, "unsubscribe", removed); err != nil {
			return err
		}
		if err := w.trades(ctx, "subscribe", added); err != nil {
			return err
		}
		mu.Lock()
		for _, id := range removed {
			delete(bars, id)
		}
		mu.Unlock()
	}
}

func symbols(subs []marketdata.StreamSub) []string {
	out := make([]string, len(subs))
	for i, s := range subs {
		out[i] = s.Symbol
	}
	slices.Sort(out)
	return out
}

// requests sends subscribe and unsubscribe messages, one per subscribePace.
type requests struct {
	conn *websocket.Conn
	sent bool
}

func (w *requests) trades(ctx context.Context, typ string, ids []string) error {
	for start := 0; start < len(ids); start += subscribeBatch {
		msg := map[string]any{"type": typ, "channel": "market_trades", "product_ids": ids[start:min(start+subscribeBatch, len(ids))]}
		if err := w.send(ctx, msg); err != nil {
			return err
		}
	}
	return nil
}

func (w *requests) send(ctx context.Context, msg map[string]any) error {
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
	b, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("%s: %w", msg["type"], err)
	}
	if err := w.conn.Write(ctx, websocket.MessageText, b); err != nil && ctx.Err() == nil {
		return fmt.Errorf("%s: %w", msg["type"], err)
	}
	return nil
}

// message is a market_trades or heartbeats message, a subscriptions answer,
// or an error.
type message struct {
	Type      string `json:"type"`
	Message   string `json:"message"`
	Channel   string `json:"channel"`
	Timestamp string `json:"timestamp"`
	Seq       int64  `json:"sequence_num"`
	Events    []struct {
		Type        string     `json:"type"`
		Trades      []rawTrade `json:"trades"`
		CurrentTime string     `json:"current_time"`
	} `json:"events"`
}

type rawTrade struct {
	ID      string `json:"trade_id"`
	Product string `json:"product_id"`
	Price   string `json:"price"`
	Size    string `json:"size"`
	Time    string `json:"time"`
}

type trade struct {
	product     string
	id, t       int64
	price, size float64
}

func (r rawTrade) parse() (trade, error) {
	t, err := time.Parse(time.RFC3339Nano, r.Time)
	if err != nil {
		return trade{}, fmt.Errorf("trade time: %w", err)
	}
	out := trade{product: r.Product, t: t.UnixMilli()}
	if out.id, err = strconv.ParseInt(r.ID, 10, 64); err != nil {
		return trade{}, fmt.Errorf("trade ID: %w", err)
	}
	if out.price, err = feed.ParseDecimal(r.Price); err != nil {
		return trade{}, fmt.Errorf("trade price: %w", err)
	}
	if out.size, err = feed.ParseDecimal(r.Size); err != nil {
		return trade{}, fmt.Errorf("trade size: %w", err)
	}
	return out, nil
}
