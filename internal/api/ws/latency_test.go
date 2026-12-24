// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"slices"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/race"
)

// TestLiveUpdateLatency_NFRPERF03 times a forming update from its publish on
// the hub, which a source's update reaches through synchronous calls in its
// stream's goroutine, to a subscriber reading its frame.
func TestLiveUpdateLatency_NFRPERF03(t *testing.T) {
	const (
		updates = 200
		budget  = 100 * time.Millisecond
	)
	hub, url, _ := start(t)
	c := dial(t, url, Protocol)
	write(t, c, `{"type":"subscribe","id":"r1","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`)
	expect(t, c, `{"type":"subscribed","sub":"c1","seq":0,"lastClosedT":120000}`)

	var wall clock.System
	took := make([]time.Duration, updates)
	for i := range took {
		start := wall.Now()
		hub.PublishConflatable(demo, marketdata.CandleUpdate{T: 180_000, O: 1, H: 2, L: 1, C: 1 + float64(i)/updates})
		if _, _, err := c.Read(t.Context()); err != nil {
			t.Fatalf("read update %d: %v", i, err)
		}
		took[i] = wall.Now().Sub(start)
	}
	slices.Sort(took)
	p50, p95 := took[updates/2], took[updates*95/100-1]
	t.Logf("NFR-PERF-03: %d updates, hub to frame read: p50 %v, p95 %v (budget %v)", updates, p50, p95, budget)
	// The budget is for the whole path to the browser's render, so the server's
	// share needs no CI allowance.
	if p95 > budget && !race.Enabled {
		t.Errorf("p95 %v, want at most %v", p95, budget)
	}
}
