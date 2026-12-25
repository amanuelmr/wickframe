// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// Linger is how long a series keeps streaming after its last user leaves.
const Linger = 60 * time.Second

var reconnectBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// A connection that streamed at least this long before failing starts its
// backoff over.
const stableStream = time.Minute

// StreamState is whether a series' stream is up.
type StreamState string

// Stream states, as the WebSocket protocol's status message names them.
const (
	StreamConnected    StreamState = "connected"
	StreamDisconnected StreamState = "disconnected"
	StreamDisabled     StreamState = "disabled" // its source was disabled or deleted
)

// Streams streams a source's series while they have users, packed onto
// connections of at most the connector's MaxStreamsPerConnection series.
type Streams struct {
	c        Connector
	sink     StreamSink
	statuses *bus.Hub[StreamState]
	clk      clock.Clock
	log      *slog.Logger
	max      int

	mu     sync.Mutex
	ctx    context.Context // Run's, while it runs
	wg     sync.WaitGroup
	series map[StreamSub]*seriesUse
	conns  []*streamConn
}

type seriesUse struct {
	id      int32
	session string // the instrument's
	users   int
	stop    *time.Timer // the linger after the last user left
	conn    *streamConn
	// resumed is true until the first closed bar since the series' stream
	// started or restarted.
	resumed bool
	// up is true from the first update since the series' stream started
	// until it ends.
	up   bool
	last int64 // open time of the newest closed bar delivered
}

type streamConn struct {
	subs    map[StreamSub]bool
	changes chan []StreamSub // the newest set; a send replaces an unread one
	cancel  context.CancelFunc
	retryAt time.Time // when it restarts after err, until an update arrives
	err     error
}

// NewStreams returns Streams for a connector, which sends updates to sink with
// their InstrumentID set, and publishes on statuses, under each series'
// CandleTopic, when its stream goes down and when it is back.
func NewStreams(c Connector, sink StreamSink, statuses *bus.Hub[StreamState], clk clock.Clock, log *slog.Logger) *Streams {
	return &Streams{
		c: c, sink: sink, statuses: statuses, clk: clk, log: log, max: c.Info().Limits.MaxStreamsPerConnection,
		series: make(map[StreamSub]*seriesUse),
	}
}

// Acquire adds a user of an instrument's series and returns the function that
// removes it. The first user starts the series; Linger after the last one
// leaves, it stops. Instruments that are not active are never streamed: they
// send nothing, and a connection carrying only those would be taken for dead.
func (s *Streams) Acquire(in Instrument, tf Timeframe) (release func()) {
	if in.Status != StatusActive {
		return func() {}
	}
	sub := StreamSub{Symbol: in.Symbol, TF: tf}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.series[sub]
	if u == nil {
		u = &seriesUse{id: in.ID, session: in.Session, resumed: true}
		s.series[sub] = u
		s.attach(sub, u)
	}
	u.users++
	if u.stop != nil {
		u.stop.Stop()
		u.stop = nil
	}
	var once sync.Once
	return func() { once.Do(func() { s.release(sub, u) }) }
}

func (s *Streams) release(sub StreamSub, u *seriesUse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.users--; u.users > 0 {
		return
	}
	u.stop = time.AfterFunc(Linger, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// A user may have returned while this waited for the lock.
		if u.users == 0 && s.series[sub] == u {
			delete(s.series, sub)
			s.detach(sub, u)
		}
	})
}

// attach puts a series on the first connection with room, or a new one. It is
// called with s.mu held.
func (s *Streams) attach(sub StreamSub, u *seriesUse) {
	for _, c := range s.conns {
		if s.max == 0 || len(c.subs) < s.max {
			c.subs[sub] = true
			u.conn = c
			c.notify()
			return
		}
	}
	c := &streamConn{subs: map[StreamSub]bool{sub: true}, changes: make(chan []StreamSub, 1)}
	u.conn = c
	s.conns = append(s.conns, c)
	if s.ctx != nil {
		s.start(s.ctx, c)
	}
}

// detach takes a series off its connection, closing the connection when it
// was the last. It is called with s.mu held.
func (s *Streams) detach(sub StreamSub, u *seriesUse) {
	c := u.conn
	delete(c.subs, sub)
	if len(c.subs) > 0 {
		c.notify()
		return
	}
	s.conns = slices.DeleteFunc(s.conns, func(x *streamConn) bool { return x == c })
	if c.cancel != nil {
		c.cancel()
	}
}

// notify hands the connection its current set. It is called with s.mu held,
// which makes it the only sender.
func (c *streamConn) notify() {
	select {
	case <-c.changes:
	default:
	}
	c.changes <- c.set()
}

func (c *streamConn) set() []StreamSub {
	return slices.SortedFunc(maps.Keys(c.subs), func(a, b StreamSub) int {
		return cmp.Or(strings.Compare(a.Symbol, b.Symbol), cmp.Compare(a.TF, b.TF))
	})
}

// Run streams the series in use until ctx is done.
func (s *Streams) Run(ctx context.Context) error {
	s.mu.Lock()
	s.ctx = ctx
	for _, c := range s.conns {
		s.start(ctx, c)
	}
	s.mu.Unlock()
	<-ctx.Done()
	s.mu.Lock()
	s.ctx = nil
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

// start runs a connection's stream under Run's ctx. It is called with s.mu
// held.
func (s *Streams) start(runCtx context.Context, c *streamConn) {
	ctx, cancel := context.WithCancel(runCtx)
	c.cancel = cancel
	s.wg.Go(func() { s.keep(ctx, c) })
}

// keep runs a connection's stream with its current set until ctx is done,
// restarting it with backoff when it ends.
func (s *Streams) keep(ctx context.Context, c *streamConn) {
	for failures := 0; ; {
		s.mu.Lock()
		select {
		case <-c.changes: // the set read below is newer
		default:
		}
		subs := c.set()
		for _, sub := range subs {
			s.series[sub].resumed = true
		}
		s.mu.Unlock()

		started := s.clk.Now()
		err := s.c.Stream(ctx, subs, c.changes, sinkFunc(s.deliver))
		if ctx.Err() != nil {
			return
		}
		if s.clk.Now().Sub(started) >= stableStream {
			failures = 0
		}
		delay := reconnectBackoff.Delay(failures)
		failures++
		s.mu.Lock()
		c.retryAt, c.err = s.clk.Now().Add(delay), err
		down := make([]string, 0, len(c.subs))
		for sub := range c.subs {
			use := s.series[sub]
			use.up = false
			down = append(down, CandleTopic(use.id, sub.TF))
		}
		s.mu.Unlock()
		for _, topic := range down {
			s.statuses.Publish(topic, StreamDisconnected)
		}
		s.log.Warn("market data stream ended", "source", s.c.Info().ID, "series", len(subs), logx.KeyErr, err, "restart_in", delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// deliver sets an update's InstrumentID, Resumed and After and passes it on,
// dropping updates of series that have stopped.
func (s *Streams) deliver(u CandleUpdate) {
	s.mu.Lock()
	use := s.series[u.Sub]
	back := use != nil && !use.up
	if use != nil {
		use.up = true
		use.conn.retryAt, use.conn.err = time.Time{}, nil
		u.InstrumentID = use.id
		u.Resumed = u.Closed && use.resumed
		use.resumed = use.resumed && !u.Closed
		if u.Closed {
			if u.Resumed {
				u.After, u.Session = use.last, use.session
			}
			use.last = max(use.last, u.T)
		}
	}
	s.mu.Unlock()
	if back {
		s.statuses.Publish(CandleTopic(u.InstrumentID, u.Sub.TF), StreamConnected)
	}
	if use != nil {
		s.sink.Candle(u)
	}
}

// Failing returns the earliest time a failed connection restarts and why it
// failed, or a zero time when none is failing.
func (s *Streams) Failing() (retryAt time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		if !c.retryAt.IsZero() && (retryAt.IsZero() || c.retryAt.Before(retryAt)) {
			retryAt, err = c.retryAt, c.err
		}
	}
	return retryAt, err
}

type sinkFunc func(CandleUpdate)

func (f sinkFunc) Candle(u CandleUpdate) { f(u) }
