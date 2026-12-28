// SPDX-License-Identifier: AGPL-3.0-only

package alpaca

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

const (
	authTimeout = 10 * time.Second
	// Alpaca is silent outside trading hours and sends no heartbeat, so a
	// ping every 10 s finds a dead connection; it is also how often daily
	// bars are closed.
	defaultTick = 10 * time.Second
	// How long a minute's corrections are counted, well past the half
	// minute in which Alpaca sends them.
	revWindow = 15 * time.Minute
	// After a refused connection, as a 429 from too many attempts.
	connectionPause = time.Minute
)

// Stream implements marketdata.Connector for 1m and 1D series on one
// connection. A minute bar arrives closed, and a later trade in it as an
// updated bar, which is sent as a correction. A daily bar is forming until
// a minute after its session closes, then closed; an update after that is a
// correction.
func (c *Connector) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	if err := checkSubs(subs); err != nil {
		return fmt.Errorf("alpaca stream: %w", err)
	}
	if err := c.dials.Reserve(ctx, 1); err != nil {
		return fmt.Errorf("alpaca stream: %w", err)
	}
	conn, res, err := websocket.Dial(ctx, c.wss, nil) //nolint:bodyclose // closed by the library
	if err != nil {
		if res != nil && res.StatusCode == http.StatusTooManyRequests {
			c.dials.Pause(connectionPause)
		}
		return fmt.Errorf("alpaca stream: %w", err)
	}
	defer conn.CloseNow() //nolint:errcheck // the stream is over either way
	conn.SetReadLimit(1 << 20)
	if err := c.authenticate(ctx, conn); err != nil {
		return fmt.Errorf("alpaca stream: %w", err)
	}

	st := &streamState{c: c, sink: sink, subs: map[marketdata.StreamSub]bool{}, days: map[string]*marketdata.CandleUpdate{}, revs: map[string]map[int64]int16{}}
	for _, s := range subs {
		st.subs[s] = true
	}
	if err := send(ctx, conn, "subscribe", subs); err != nil {
		return fmt.Errorf("alpaca stream: %w", err)
	}
	rctx, cancel := context.WithCancelCause(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel(nil)
	wg.Go(func() {
		if err := st.manage(rctx, conn, changes); err != nil {
			cancel(err)
		}
	})
	wg.Go(func() {
		if err := st.tick(rctx, conn); err != nil {
			cancel(err)
		}
	})

	for {
		_, data, err := conn.Read(rctx)
		if err != nil {
			if cause := context.Cause(rctx); cause != nil {
				err = cause
			}
			return fmt.Errorf("alpaca stream: %w", err)
		}
		var msgs []message
		if err := json.Unmarshal(data, &msgs); err != nil {
			return fmt.Errorf("alpaca stream: %w", err)
		}
		for _, m := range msgs {
			switch m.T {
			case "error":
				return fmt.Errorf("alpaca stream: %w", c.refusal(m))
			case "b", "u":
				st.minute(m)
			case "d":
				st.day(m)
			}
		}
	}
}

// authenticate reads the welcome and sends the key, which Alpaca requires
// within 10 s of connecting.
func (c *Connector) authenticate(ctx context.Context, conn *websocket.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	if err := c.expect(ctx, conn, "connected"); err != nil {
		return err
	}
	msg, err := json.Marshal(auth{Action: "auth", Key: c.key, Secret: c.secret})
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	return c.expect(ctx, conn, "authenticated")
}

func (c *Connector) expect(ctx context.Context, conn *websocket.Conn, want string) error {
	_, data, err := conn.Read(ctx)
	if err != nil {
		return fmt.Errorf("waiting for %s: %w", want, err)
	}
	var msgs []message
	if err := json.Unmarshal(data, &msgs); err != nil {
		return fmt.Errorf("waiting for %s: %w", want, err)
	}
	for _, m := range msgs {
		if m.T == "error" {
			return c.refusal(m)
		}
		if m.T == "success" && m.Msg == want {
			return nil
		}
	}
	return fmt.Errorf("got %.200q, want %s", c.redact(data), want)
}

// refusal explains an error message of the stream.
func (c *Connector) refusal(m message) error {
	m.Msg = string(c.redact([]byte(m.Msg)))
	switch m.Code {
	case 401, 402:
		return fmt.Errorf("%w: Alpaca refused the API key (%d %s)", marketdata.ErrRefused, m.Code, m.Msg)
	case 405:
		return fmt.Errorf("the Alpaca plan streams no more symbols at once, 30 on the free plan: close charts or alerts of other symbols (%d %s)", m.Code, m.Msg)
	case 406:
		return fmt.Errorf("another connection uses this API key, and the free plan allows one (%d %s)", m.Code, m.Msg)
	case 409:
		return fmt.Errorf("%w: the Alpaca plan does not include the %s feed (%d %s)", marketdata.ErrRefused, c.feed, m.Code, m.Msg)
	default:
		return fmt.Errorf("%d %s", m.Code, m.Msg)
	}
}

func checkSubs(subs []marketdata.StreamSub) error {
	for _, s := range subs {
		if s.TF != marketdata.TF1m && s.TF != marketdata.TF1D {
			return fmt.Errorf("timeframe %v is not streamed", s.TF)
		}
	}
	return nil
}

// streamState routes a connection's bars. Updates are sent under mu, so
// tick's closing of a day keeps its place among the day's updates.
type streamState struct {
	c    *Connector
	sink marketdata.StreamSink

	mu   sync.Mutex
	subs map[marketdata.StreamSub]bool
	days map[string]*marketdata.CandleUpdate // the newest day of each symbol
	revs map[string]map[int64]int16          // corrections of each symbol's recent minutes
}

func (st *streamState) minute(m message) {
	sub := marketdata.StreamSub{Symbol: m.S, TF: marketdata.TF1m}
	if !st.c.cal.Open(m.Time) {
		return
	}
	u := marketdata.CandleUpdate{Sub: sub, T: m.Time.UnixMilli(), O: m.O, H: m.H, L: m.L, C: m.C, V: m.V, Closed: true}
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.subs[sub] {
		return
	}
	if m.T == "u" {
		revs := st.revs[m.S]
		if revs == nil {
			revs = map[int64]int16{}
			st.revs[m.S] = revs
		}
		maps.DeleteFunc(revs, func(t int64, _ int16) bool { return t < u.T-revWindow.Milliseconds() })
		revs[u.T]++
		u.Rev = revs[u.T]
	}
	st.sink.Candle(u)
}

func (st *streamState) day(m message) {
	sub := marketdata.StreamSub{Symbol: m.S, TF: marketdata.TF1D}
	y, mo, d := m.Time.In(st.c.cal.Zone).Date()
	u := marketdata.CandleUpdate{Sub: sub, T: time.Date(y, mo, d, 0, 0, 0, 0, time.UTC).UnixMilli(), O: m.O, H: m.H, L: m.L, C: m.C, V: m.V}
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.subs[sub] {
		return
	}
	prev := st.days[m.S]
	switch {
	case prev != nil && prev.T > u.T:
		return
	case prev != nil && prev.T < u.T && !prev.Closed:
		prev.Closed = true
		st.sink.Candle(*prev)
	case prev != nil && prev.T == u.T && prev.Closed:
		u.Closed, u.Rev = true, prev.Rev+1
	}
	st.days[m.S] = &u
	st.sink.Candle(u)
}

// tick pings the server and closes the days whose sessions have ended.
func (st *streamState) tick(ctx context.Context, conn *websocket.Conn) error {
	t := time.NewTicker(st.c.tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		pctx, cancel := context.WithTimeout(ctx, st.c.tick)
		err := conn.Ping(pctx)
		cancel()
		if err != nil && ctx.Err() == nil {
			return fmt.Errorf("ping: %w", err)
		}
		now := st.c.clk.Now()
		st.mu.Lock()
		for _, u := range st.days {
			day := time.UnixMilli(u.T).UTC()
			h, ok := st.c.cal.Day(day.Date())
			if !u.Closed && (!ok || !closeOf(h).After(now)) {
				u.Closed = true
				st.sink.Candle(*u)
			}
		}
		st.mu.Unlock()
	}
}

// manage applies each set from changes. A series joins subs before it is
// subscribed and leaves after it is unsubscribed.
func (st *streamState) manage(ctx context.Context, conn *websocket.Conn, changes <-chan []marketdata.StreamSub) error {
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
		st.mu.Lock()
		var added, removed []marketdata.StreamSub
		for _, s := range subs {
			if !st.subs[s] {
				added = append(added, s)
				st.subs[s] = true
			}
		}
		for s := range st.subs {
			if !slices.Contains(subs, s) {
				removed = append(removed, s)
			}
		}
		st.mu.Unlock()
		if err := send(ctx, conn, "unsubscribe", removed); err != nil {
			return err
		}
		if err := send(ctx, conn, "subscribe", added); err != nil {
			return err
		}
		st.mu.Lock()
		for _, s := range removed {
			delete(st.subs, s)
			if s.TF == marketdata.TF1D {
				delete(st.days, s.Symbol)
			}
		}
		st.mu.Unlock()
	}
}

func send(ctx context.Context, conn *websocket.Conn, action string, subs []marketdata.StreamSub) error {
	if len(subs) == 0 {
		return nil
	}
	r := request{Action: action, Bars: []string{}, UpdatedBars: []string{}, DailyBars: []string{}}
	for _, s := range subs {
		if s.TF == marketdata.TF1D {
			r.DailyBars = append(r.DailyBars, s.Symbol)
		} else {
			r.Bars = append(r.Bars, s.Symbol)
			r.UpdatedBars = append(r.UpdatedBars, s.Symbol)
		}
	}
	msg, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

type auth struct {
	Action string `json:"action"`
	Key    string `json:"key"`
	Secret string `json:"secret"`
}

type request struct {
	Action      string   `json:"action"`
	Bars        []string `json:"bars"`
	UpdatedBars []string `json:"updatedBars"`
	DailyBars   []string `json:"dailyBars"`
}

// message is one element of a stream message: a bar, a status or an error.
type message struct {
	T    string    `json:"T"`
	Msg  string    `json:"msg"`
	Code int       `json:"code"`
	S    string    `json:"S"`
	Time time.Time `json:"t"`
	O    float64   `json:"o"`
	H    float64   `json:"h"`
	L    float64   `json:"l"`
	C    float64   `json:"c"`
	V    float64   `json:"v"`
}
