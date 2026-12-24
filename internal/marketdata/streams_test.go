// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// streamStub records each stream's start, set changes and end, and ends the
// running stream with any error sent on fail.
type streamStub struct {
	stubConnector
	max  int
	fail chan error

	mu     sync.Mutex
	events []string
	sinks  []marketdata.StreamSink
}

func (s *streamStub) Info() marketdata.ConnectorInfo {
	return marketdata.ConnectorInfo{ID: "stub", StreamTimeframes: s.native, Limits: marketdata.Limits{MaxStreamsPerConnection: s.max}}
}

func (s *streamStub) record(event string, subs []marketdata.StreamSub) {
	names := make([]string, len(subs))
	for i, sub := range subs {
		names[i] = sub.Symbol + "/" + sub.TF.String()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, strings.TrimSpace(event+" "+strings.Join(names, " ")))
}

func (s *streamStub) Stream(ctx context.Context, subs []marketdata.StreamSub, changes <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	s.record("start", subs)
	s.mu.Lock()
	s.sinks = append(s.sinks, sink)
	s.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			s.record("end", subs)
			return fmt.Errorf("stub stream: %w", ctx.Err())
		case next := <-changes:
			subs = next
			s.record("change", subs)
		case err := <-s.fail:
			return err
		}
	}
}

// take returns the events since the last call.
func (s *streamStub) take() []string {
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.events
	s.events = nil
	return out
}

func instrumentNamed(id int32, symbol string) marketdata.Instrument {
	return marketdata.Instrument{ID: id, Source: "stub", Symbol: symbol, Status: marketdata.StatusActive}
}

var (
	instA = instrumentNamed(1, "A")
	instB = instrumentNamed(2, "B")
	instC = instrumentNamed(3, "C")
)

// running starts Streams over stub, stopped when the test ends.
func running(t *testing.T, stub *streamStub, sink marketdata.StreamSink) *marketdata.Streams {
	t.Helper()
	if sink == nil {
		sink = sinkFunc(func(marketdata.CandleUpdate) {})
	}
	s := marketdata.NewStreams(stub, sink, bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return s
}

// expectEvents compares the events since the last check, sorted, since
// connections run concurrently.
func expectEvents(t *testing.T, stub *streamStub, step string, want ...string) {
	t.Helper()
	got := stub.take()
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s: events (-want +got):\n%s", step, diff)
	}
}

func TestStreamsStartOnTheFirstUserAndAddToTheOpenConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{}
		s := running(t, stub, nil)
		s.Acquire(instA, marketdata.TF1m)
		expectEvents(t, stub, "first user of A", "start A/1m")
		s.Acquire(instB, marketdata.TF1m)
		expectEvents(t, stub, "first user of B", "change A/1m B/1m")
		s.Acquire(instA, marketdata.TF1m)
		s.Acquire(instA, marketdata.TF5m)
		expectEvents(t, stub, "a second user of A 1m and a first of A 5m", "change A/1m A/5m B/1m")
	})
}

func TestStreamsStopASeriesLingerAfterItsLastUserLeaves(t *testing.T) {
	for _, order := range []string{"AB", "BA"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stub := &streamStub{}
				s := running(t, stub, nil)
				release := map[byte]func(){
					'A': s.Acquire(instA, marketdata.TF1m),
					'B': s.Acquire(instB, marketdata.TF1m),
				}
				secondA := s.Acquire(instA, marketdata.TF1m)
				stub.take()
				secondA()
				expectEvents(t, stub, "A still has a user")

				first, last := order[0], order[1]
				release[first]()
				time.Sleep(marketdata.Linger - time.Second)
				expectEvents(t, stub, "before the linger ends")
				time.Sleep(time.Second)
				expectEvents(t, stub, "after the linger", "change "+string(last)+"/1m")

				release[last]()
				release[last]() // a second call does nothing
				time.Sleep(marketdata.Linger)
				expectEvents(t, stub, "after the last user's linger", "end "+string(last)+"/1m")
			})
		})
	}
}

func TestStreamsNeverStreamAnInstrumentThatDoesNotTrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{}
		s := running(t, stub, nil)
		for _, status := range []marketdata.InstrumentStatus{marketdata.StatusHalted, marketdata.StatusDelisted} {
			in := instA
			in.Status = status
			s.Acquire(in, marketdata.TF1m)()
		}
		expectEvents(t, stub, "halted and delisted instruments")
	})
}

func TestStreamsKeepStreamingForAUserWhoReturnsWithinTheLinger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{}
		s := running(t, stub, nil)
		release := s.Acquire(instA, marketdata.TF1m)
		stub.take()
		release()
		time.Sleep(marketdata.Linger / 2)
		release = s.Acquire(instA, marketdata.TF1m)
		time.Sleep(marketdata.Linger / 4)
		release()
		// The first linger would have ended now; the second has not.
		time.Sleep(marketdata.Linger/2 + time.Second)
		expectEvents(t, stub, "a user back within the linger, who leaves again")
		time.Sleep(marketdata.Linger / 2)
		expectEvents(t, stub, "the second linger ends", "end A/1m")
	})
}

func TestStreamsPackSeriesOntoConnectionsWithinTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{max: 2}
		s := running(t, stub, nil)
		releaseA := s.Acquire(instA, marketdata.TF1m)
		expectEvents(t, stub, "A", "start A/1m")
		s.Acquire(instB, marketdata.TF1m)
		s.Acquire(instC, marketdata.TF1m)
		expectEvents(t, stub, "B and C, two per connection", "change A/1m B/1m", "start C/1m")
		releaseA()
		time.Sleep(marketdata.Linger + time.Second)
		expectEvents(t, stub, "A stops", "change B/1m")
		s.Acquire(instA, marketdata.TF5m)
		expectEvents(t, stub, "a series joins the connection with room", "change A/5m B/1m")
	})
}

func TestStreamsReconnectWithTheSeriesInUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{fail: make(chan error)}
		s := running(t, stub, nil)
		s.Acquire(instA, marketdata.TF1m)
		stub.take()
		stub.fail <- errors.New("connection reset")
		s.Acquire(instB, marketdata.TF1m) // while the connection is down
		time.Sleep(2 * time.Second)       // past the first backoff of at most 1 s
		expectEvents(t, stub, "after the reconnect", "start A/1m B/1m")
	})
}

func TestStreamsStartSeriesAcquiredBeforeRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{}
		s := marketdata.NewStreams(stub, sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.DiscardHandler))
		s.Acquire(instA, marketdata.TF1m)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = s.Run(ctx)
		}()
		expectEvents(t, stub, "Run", "start A/1m")
		cancel()
		<-done
		expectEvents(t, stub, "after Run", "end A/1m")
	})
}

func TestStreamsSetTheInstrumentIDAndDropStoppedSeries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{}
		var got []marketdata.CandleUpdate
		s := running(t, stub, sinkFunc(func(u marketdata.CandleUpdate) { got = append(got, u) }))
		s.Acquire(instB, marketdata.TF1m)
		stub.take()
		sink := stub.sinks[0]
		sink.Candle(marketdata.CandleUpdate{Sub: marketdata.StreamSub{Symbol: "B", TF: marketdata.TF1m}, T: 1})
		sink.Candle(marketdata.CandleUpdate{Sub: marketdata.StreamSub{Symbol: "Z", TF: marketdata.TF1m}, T: 2})
		want := []marketdata.CandleUpdate{{InstrumentID: 2, Sub: marketdata.StreamSub{Symbol: "B", TF: marketdata.TF1m}, T: 1}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("delivered (-want +got):\n%s", diff)
		}
	})
}

func TestStreamsMarkTheFirstClosedBarAfterEachStartResumedWithTheNewestBefore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{fail: make(chan error)}
		var resumed [][2]int64
		s := running(t, stub, sinkFunc(func(u marketdata.CandleUpdate) {
			if u.Resumed {
				resumed = append(resumed, [2]int64{u.After, u.T})
			}
		}))
		s.Acquire(instA, marketdata.TF1m)
		stub.take()
		send := func(t int64, closed bool) {
			stub.mu.Lock()
			sink := stub.sinks[len(stub.sinks)-1]
			stub.mu.Unlock()
			sink.Candle(marketdata.CandleUpdate{Sub: marketdata.StreamSub{Symbol: "A", TF: marketdata.TF1m}, T: t, Closed: closed})
		}
		send(1, false)
		send(1, true)
		send(2, true)
		stub.fail <- errors.New("connection reset")
		time.Sleep(2 * time.Second)
		stub.take()
		send(5, false)
		send(5, true)
		send(6, true)
		if diff := cmp.Diff([][2]int64{{0, 1}, {2, 5}}, resumed); diff != "" {
			t.Errorf("resumed bars (-want +got):\n%s", diff)
		}
	})
}

func TestStreamsPublishASeriesGoingDownAndComingBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stub := &streamStub{fail: make(chan error)}
		statuses := bus.New[marketdata.StreamState]()
		sub := statuses.SubscribeLossless(marketdata.CandleTopic(instA.ID, marketdata.TF1m))
		var got []marketdata.StreamState
		go func() {
			for {
				st, err := sub.Next(t.Context())
				if err != nil {
					return
				}
				got = append(got, st)
			}
		}()
		s := marketdata.NewStreams(stub, sinkFunc(func(marketdata.CandleUpdate) {}), statuses, clock.System{}, slog.New(slog.DiscardHandler))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { _ = s.Run(ctx) }()
		s.Acquire(instA, marketdata.TF1m)
		stub.take()
		send := func() {
			stub.mu.Lock()
			sink := stub.sinks[len(stub.sinks)-1]
			stub.mu.Unlock()
			sink.Candle(marketdata.CandleUpdate{Sub: marketdata.StreamSub{Symbol: "A", TF: marketdata.TF1m}, T: 1})
		}
		send()
		send()
		stub.fail <- errors.New("connection reset")
		time.Sleep(2 * time.Second) // reconnected, with no update yet
		synctest.Wait()
		if diff := cmp.Diff([]marketdata.StreamState{marketdata.StreamConnected, marketdata.StreamDisconnected}, got); diff != "" {
			t.Errorf("before the first update after the reconnect (-want +got):\n%s", diff)
		}
		send()
		synctest.Wait()
		if got[len(got)-1] != marketdata.StreamConnected {
			t.Errorf("after it: %v, want connected", got)
		}
		cancel()
		sub.Close()
	})
}

type sinkFunc func(marketdata.CandleUpdate)

func (f sinkFunc) Candle(u marketdata.CandleUpdate) { f(u) }
