// SPDX-License-Identifier: AGPL-3.0-only

package fake_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/fake"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/pkg/connectortest"
)

var (
	start = time.Date(2026, 1, 1, 0, 0, 30, 0, time.UTC)
	t0    = start.Truncate(time.Minute).UnixMilli()
	demo  = marketdata.StreamSub{Symbol: "DEMO", TF: marketdata.TF1m}
)

// closeCounter cancels its stream after n closed updates.
type closeCounter struct {
	n      int
	cancel context.CancelFunc
}

func (c *closeCounter) Candle(u marketdata.CandleUpdate) {
	if u.Closed {
		if c.n--; c.n == 0 {
			c.cancel()
		}
	}
}

func TestConformance(t *testing.T) {
	connectortest.Run(t, connectortest.Fixture{
		New: func(t *testing.T) marketdata.Connector {
			c := fake.New(fake.Scenario{Seed: 3, Price: 100, Loop: true, Steps: []fake.Step{
				{Kind: fake.Tick, Wait: time.Millisecond},
				{Kind: fake.Tick, Wait: time.Millisecond},
				{Kind: fake.Close, Wait: time.Millisecond},
			}}, clock.NewFake(start))
			// Six bars of history: five to serve and one opening at the range's end.
			ctx, cancel := context.WithCancel(t.Context())
			_ = c.Stream(ctx, []marketdata.StreamSub{demo}, nil, &closeCounter{n: 6, cancel: cancel})
			return c
		},
		History: marketdata.HistoryRequest{Symbol: "DEMO", TF: marketdata.TF1m, From: t0, To: t0 + 5*60_000},
		Empty:   marketdata.HistoryRequest{Symbol: "DEMO", TF: marketdata.TF1m, From: t0 - 5*60_000, To: t0},
		Stream:  demo,
	})
}

func TestHistoryRunsAlongsideStream(t *testing.T) {
	c := fake.New(fake.Scenario{Seed: 1, Price: 100, Loop: true, Steps: []fake.Step{{Kind: fake.Close, Wait: time.Millisecond}}}, clock.NewFake(start))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- c.Stream(ctx, []marketdata.StreamSub{demo}, nil, &closeCounter{n: 50, cancel: cancel}) }()
	for ctx.Err() == nil {
		if _, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "DEMO", TF: marketdata.TF1m, From: 0, To: 1 << 62}); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Stream = %v, want context.Canceled", err)
	}
}

func TestStreamSwitchesToANewSetOfSeries(t *testing.T) {
	other := marketdata.StreamSub{Symbol: "OTHER", TF: marketdata.TF5m}
	c := fake.New(fake.Scenario{Seed: 1, Price: 100, Loop: true, Steps: []fake.Step{{Kind: fake.Tick, Wait: time.Millisecond}}}, clock.NewFake(start))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	changes := make(chan []marketdata.StreamSub)
	updates := make(chan marketdata.CandleUpdate)
	done := make(chan error, 1)
	sink := sinkFunc(func(u marketdata.CandleUpdate) {
		select {
		case updates <- u:
		case <-ctx.Done():
		}
	})
	go func() { done <- c.Stream(ctx, []marketdata.StreamSub{demo}, changes, sink) }()

	if u := <-updates; u.Sub != demo {
		t.Fatalf("first update for %+v, want %+v", u.Sub, demo)
	}
	// The step that was due may still send for DEMO; after it, only OTHER.
	go func() { changes <- []marketdata.StreamSub{other} }()
	deadline := time.After(5 * time.Second)
	for seen := 0; seen < 3; {
		select {
		case u := <-updates:
			if u.Sub == other {
				seen++
			} else if seen > 0 {
				t.Fatalf("an update for %+v after the switch", u.Sub)
			}
		case <-deadline:
			t.Fatalf("%d updates for %+v within 5s, want 3", seen, other)
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Stream = %v, want context.Canceled", err)
	}
}

type sinkFunc func(marketdata.CandleUpdate)

func (f sinkFunc) Candle(u marketdata.CandleUpdate) { f(u) }
