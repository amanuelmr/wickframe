// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata/session"
)

func TestTimeframeCodesRoundTrip(t *testing.T) {
	for tf := TF1m; tf <= TF1M; tf++ {
		got, ok := ParseTimeframe(tf.String())
		if !ok || got != tf {
			t.Errorf("ParseTimeframe(%q) = %v, %v, want %v", tf.String(), got, ok, tf)
		}
	}
	for _, code := range []string{"", "1M ", "1d", "60m", "Timeframe(0)"} {
		if tf, ok := ParseTimeframe(code); ok {
			t.Errorf("ParseTimeframe(%q) = %v, want no match", code, tf)
		}
	}
}

func TestNextBarTIsOneBarLaterInEachTimeframe(t *testing.T) {
	jan31 := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC).UnixMilli()
	for tf, want := range map[Timeframe]int64{
		TF1m: jan31 + 60_000, TF4h: jan31 + 4*3_600_000, TF1D: jan31 + 86_400_000, TF1W: jan31 + 7*86_400_000,
	} {
		if got := NextBarT(jan31, tf, "24x7"); got != want {
			t.Errorf("NextBarT(%s) = %d, want %d", tf, got, want)
		}
	}
	feb := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	if got := NextBarT(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), TF1M, "24x7"); got != feb {
		t.Errorf("NextBarT(1M of January) = %d, want February 1, %d", got, feb)
	}
}

func TestNextBarTInASessionMarketSkipsWhenItIsClosed(t *testing.T) {
	at := func(s string) int64 {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v.UnixMilli()
	}
	for _, tc := range []struct {
		t       string
		tf      Timeframe
		session string
		want    string
	}{
		{"2026-12-23T15:00:00Z", TF1m, session.USEquities, "2026-12-23T15:01:00Z"},
		{"2026-12-23T20:59:00Z", TF1m, session.USEquities, "2026-12-24T14:30:00Z"},         // the close, then the night
		{"2026-12-23T20:59:00Z", TF1m, session.USEquitiesExtended, "2026-12-23T21:00:00Z"}, // post-market
		{"2026-12-24T17:59:00Z", TF1m, session.USEquities, "2026-12-28T14:30:00Z"},         // early close, Christmas, the weekend
		{"2026-12-24T17:00:00Z", TF1h, session.USEquities, "2026-12-28T14:00:00Z"},         // hours keep the clock
		{"2026-12-24T00:00:00Z", TF1D, session.USEquities, "2026-12-28T00:00:00Z"},         // trading dates
		{"2027-03-22T00:00:00Z", TF1W, session.USEquities, "2027-03-29T00:00:00Z"},         // a week with Good Friday still trades
		{"2026-12-23T20:59:00Z", TF1m, "24x7", "2026-12-23T21:00:00Z"},
	} {
		if got := NextBarT(at(tc.t), tc.tf, tc.session); got != at(tc.want) {
			t.Errorf("NextBarT(%s, %s, %s) = %s, want %s", tc.t, tc.tf, tc.session, time.UnixMilli(got).UTC().Format(time.RFC3339), tc.want)
		}
	}
}
