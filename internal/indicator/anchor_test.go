// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"math"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func ms(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UnixMilli()
}

func TestAnchor_FRIND01_PeriodsStartAtUTCMidnightMondayAndTheFirst(t *testing.T) {
	t.Parallel()
	d, _ := indicator.Builtins.Lookup("vwap")
	for _, tt := range []struct{ anchor, at, want string }{
		{"session", "2026-03-29T00:59:59Z", "2026-03-29T00:00:00Z"}, // a European DST change moves nothing
		{"session", "2026-12-31T23:59:00Z", "2026-12-31T00:00:00Z"},
		{"week", "2026-12-23T12:00:00Z", "2026-12-21T00:00:00Z"}, // Wednesday
		{"week", "2026-12-27T23:59:00Z", "2026-12-21T00:00:00Z"}, // Sunday
		{"week", "2026-12-28T00:00:00Z", "2026-12-28T00:00:00Z"}, // Monday
		{"week", "2027-01-01T05:00:00Z", "2026-12-28T00:00:00Z"}, // across a year
		{"month", "2026-02-28T23:00:00Z", "2026-02-01T00:00:00Z"},
		{"month", "2026-03-01T00:00:00Z", "2026-03-01T00:00:00Z"},
	} {
		p, err := d.Resolve(map[string]any{"anchor": tt.anchor})
		if err != nil {
			t.Fatal(err)
		}
		if got := d.Anchor(p)(ms(tt.at)); got != ms(tt.want) {
			t.Errorf("%s at %s: %s, want %s", tt.anchor, tt.at, time.UnixMilli(got).UTC().Format(time.RFC3339), tt.want)
		}
	}
}

func TestVWAP_FRIND01_StartsOverEachSession(t *testing.T) {
	t.Parallel()
	ind, err := indicator.Builtins.New("vwap", map[string]any{"source": "close"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at                  string
		close, volume, want float64
	}{
		{"2026-12-22T23:58:00Z", 10, 0, math.NaN()}, // no volume yet
		{"2026-12-22T23:59:00Z", 20, 1, 20},
		{"2026-12-23T00:00:00Z", 30, 1, 30}, // a new session
		{"2026-12-23T00:01:00Z", 60, 2, 50},
		{"2026-12-23T00:02:00Z", 0, 0, 50},
	} {
		b := marketdata.Candle{T: ms(c.at), O: c.close, H: c.close, L: c.close, C: c.close, V: c.volume}
		if u := ind.Update(b)[0]; !same(u, c.want) {
			t.Errorf("%s: Update %v, want %v", c.at, u, c.want)
		}
		if got := ind.Close(b)[0]; !same(got, c.want) {
			t.Errorf("%s: %v, want %v", c.at, got, c.want)
		}
	}
}

func TestOBV_FRIND01_StartsOverEachWeekFromZero(t *testing.T) {
	t.Parallel()
	ind, err := indicator.Builtins.New("obv", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at                  string
		close, volume, want float64
	}{
		{"2026-12-20T12:00:00Z", 10, 5, 0},
		{"2026-12-20T13:00:00Z", 11, 3, 3},
		{"2026-12-21T00:00:00Z", 12, 7, 0}, // Monday
		{"2026-12-21T01:00:00Z", 11, 2, -2},
		{"2026-12-21T02:00:00Z", 11, 9, -2},
		{"2026-12-21T03:00:00Z", 12, 4, 2},
	} {
		got := ind.Close(marketdata.Candle{T: ms(c.at), C: c.close, V: c.volume})[0]
		if got != c.want {
			t.Errorf("%s: %v, want %v", c.at, got, c.want)
		}
	}
}
