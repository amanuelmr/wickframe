// SPDX-License-Identifier: AGPL-3.0-only

package oanda

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

const (
	// Heartbeats come every 5 s, so 15 s is three missed: inside
	// NFR-REL-02's 30 s.
	silenceTimeout = 15 * time.Second
	// grace absorbs prices that reach the stream after the heartbeat that
	// passes their minute's end (04-market-data §5.2).
	grace = 2 * time.Second
)

// Stream implements marketdata.Connector for 1m series, which it builds from
// the midpoints of the pricing stream, as OANDA streams no candles. A minute
// is sent only when the stream has an earlier price of the instrument, so
// none of the minute's are missing, and closes when a heartbeat passes its
// end plus a grace period, or a later price arrives. OANDA sends at most four
// prices a second, so a streamed minute's volume counts fewer prices than
// its candle's and its high and low can miss a price in between.
//
// A change of instruments reconnects the stream. The bars of instruments it
// keeps carry on, and the new stream's first price of each stands for those
// of the moment it took.
func (c *Connector) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	if err := checkSubs(subs); err != nil {
		return fmt.Errorf("oanda stream: %w", err)
	}
	account, err := c.accountID(ctx)
	if err != nil {
		return fmt.Errorf("oanda stream: %w", err)
	}
	bars := map[string]*minute{}
	for _, s := range subs {
		bars[s.Symbol] = &minute{sub: s}
	}
	for {
		next, err := c.run(ctx, account, bars, changes, sink)
		if err != nil {
			return fmt.Errorf("oanda stream: %w", err)
		}
		kept := map[string]*minute{}
		for _, s := range next {
			kept[s.Symbol] = bars[s.Symbol]
			if kept[s.Symbol] == nil {
				kept[s.Symbol] = &minute{sub: s}
			}
		}
		bars = kept
	}
}

// run streams the prices of bars' instruments until the stream fails or
// changes brings another set of instruments, which it returns.
func (c *Connector) run(ctx context.Context, account string, bars map[string]*minute, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) ([]marketdata.StreamSub, error) {
	if err := c.dials.Reserve(ctx, 1); err != nil {
		return nil, err //nolint:wrapcheck // Stream adds the source
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q := url.Values{"instruments": {strings.Join(slices.Sorted(maps.Keys(bars)), ",")}}
	res, err := c.send(rctx, c.streamHTTP, c.stream+"/v3/accounts/"+url.PathEscape(account)+"/pricing/stream", q) //nolint:bodyclose // closed below
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() //nolint:errcheck // read to the end or cancelled
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		return nil, c.statusError(res.StatusCode, body)
	}

	lines := make(chan []byte)
	var readErr error // set before lines closes
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			select {
			case lines <- slices.Clone(sc.Bytes()):
			case <-rctx.Done():
				return
			}
		}
		if readErr = sc.Err(); readErr == nil {
			readErr = io.ErrUnexpectedEOF
		}
	}()
	defer func() {
		cancel()
		for range lines { //nolint:revive // drain until the reader ends
		}
	}()

	silence := time.NewTimer(c.silence)
	defer silence.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err() //nolint:wrapcheck // Stream adds the source
		case <-silence.C:
			return nil, fmt.Errorf("no line in %v: %w", c.silence, context.DeadlineExceeded)
		case subs, ok := <-changes:
			if !ok {
				changes = nil
				continue
			}
			if err := checkSubs(subs); err != nil {
				return nil, err
			}
			if !sameSymbols(subs, bars) {
				return subs, nil
			}
		case line, ok := <-lines:
			if !ok {
				// Cancelling ends the body too.
				if err := ctx.Err(); err != nil {
					return nil, err //nolint:wrapcheck // Stream adds the source
				}
				return nil, readErr
			}
			silence.Reset(c.silence)
			if err := handle(line, bars, sink); err != nil {
				return nil, err
			}
		}
	}
}

func sameSymbols(subs []marketdata.StreamSub, bars map[string]*minute) bool {
	if len(subs) != len(bars) {
		return false
	}
	for _, s := range subs {
		if bars[s.Symbol] == nil {
			return false
		}
	}
	return true
}

// line is a PRICE or HEARTBEAT of the pricing stream.
type line struct {
	Type       string `json:"type"`
	Time       string `json:"time"`
	Instrument string `json:"instrument"`
	Tradeable  bool   `json:"tradeable"`
	Bids       []struct {
		Price string `json:"price"`
	} `json:"bids"`
	Asks []struct {
		Price string `json:"price"`
	} `json:"asks"`
}

func handle(data []byte, bars map[string]*minute, sink marketdata.StreamSink) error {
	var l line
	if err := json.Unmarshal(data, &l); err != nil {
		return err //nolint:wrapcheck // json adds the position
	}
	t, err := parseTime(l.Time)
	if err != nil {
		return err
	}
	switch l.Type {
	case "HEARTBEAT":
		for _, id := range slices.Sorted(maps.Keys(bars)) {
			if b := bars[id]; b.forming && t >= b.bar.T+time.Minute.Milliseconds()+grace.Milliseconds() {
				b.close(sink)
			}
		}
	case "PRICE":
		b := bars[l.Instrument]
		if b == nil || t <= b.last {
			return nil
		}
		if l.Tradeable && len(l.Bids) > 0 && len(l.Asks) > 0 {
			var bid, ask float64
			if err := parseDecimals([]string{l.Bids[0].Price, l.Asks[0].Price}, &bid, &ask); err != nil {
				return err
			}
			b.add(t, (bid+ask)/2, sink)
		}
		b.last = t
	}
	return nil
}

// minute is an instrument's 1m bar so far.
type minute struct {
	sub     marketdata.StreamSub
	last    int64 // time of the newest price, or 0
	bar     marketdata.CandleUpdate
	forming bool // whether bar is open
	whole   bool // whether the stream had the instrument's price before bar
	closed  int64
}

func (b *minute) add(t int64, price float64, sink marketdata.StreamSink) {
	open := t - t%time.Minute.Milliseconds()
	if b.forming && open > b.bar.T {
		b.close(sink)
	}
	switch {
	case open <= b.closed:
		return // late for a bar already closed
	case !b.forming:
		b.bar = marketdata.CandleUpdate{Sub: b.sub, T: open, O: price, H: price, L: price, C: price, V: 1}
		b.forming, b.whole = true, b.last > 0 && b.last < open
	default:
		b.bar.H, b.bar.L, b.bar.C, b.bar.V = max(b.bar.H, price), min(b.bar.L, price), price, b.bar.V+1
	}
	if b.whole {
		sink.Candle(b.bar)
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

func checkSubs(subs []marketdata.StreamSub) error {
	if len(subs) > limits.MaxStreamsPerConnection {
		return fmt.Errorf("%d subscriptions, at most %d per connection", len(subs), limits.MaxStreamsPerConnection)
	}
	for _, s := range subs {
		if s.TF != marketdata.TF1m {
			return fmt.Errorf("timeframe %v is not streamed", s.TF)
		}
	}
	return nil
}
