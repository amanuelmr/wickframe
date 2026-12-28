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
		{"2026-12-24T17:30:00Z", TF1h, session.USEquities, "2026-12-28T14:30:00Z"},         // hours count from 9:30
		{"2026-12-23T22:30:00Z", TF4h, session.USEquitiesExtended, "2026-12-24T06:30:00Z"}, // the 1:30 bar holds the 4:00 open
		{"2027-03-12T20:30:00Z", TF2h, session.USEquities, "2027-03-15T13:30:00Z"},         // over the change to daylight time
		{"2026-12-24T00:00:00Z", TF1D, session.USEquities, "2026-12-28T00:00:00Z"},         // trading dates
		{"2027-03-22T00:00:00Z", TF1W, session.USEquities, "2027-03-29T00:00:00Z"},         // a week with Good Friday still trades
		{"2027-01-01T21:59:00Z", TF1m, session.FX, "2027-01-03T22:00:00Z"},                 // Friday 17:00 New York, then Sunday 17:00
		{"2027-07-09T20:59:00Z", TF1m, session.FX, "2027-07-11T21:00:00Z"},                 // the same in summer time
		{"2027-01-01T21:00:00Z", TF1h, session.FX, "2027-01-03T22:00:00Z"},
		{"2026-12-29T02:00:00Z", TF4h, session.FX, "2026-12-29T06:00:00Z"}, // 4-hour bars count from 17:00
		{"2027-01-01T18:00:00Z", TF4h, session.FX, "2027-01-03T22:00:00Z"},
		{"2027-01-01T00:00:00Z", TF1D, session.FX, "2027-01-04T00:00:00Z"}, // trading dates, Monday's opening on Sunday
		{"2026-12-23T20:59:00Z", TF1m, "24x7", "2026-12-23T21:00:00Z"},
	} {
		if got := NextBarT(at(tc.t), tc.tf, tc.session); got != at(tc.want) {
			t.Errorf("NextBarT(%s, %s, %s) = %s, want %s", tc.t, tc.tf, tc.session, time.UnixMilli(got).UTC().Format(time.RFC3339), tc.want)
		}
	}
}

func TestBarOpenCountsHoursFromTheSessionOpen(t *testing.T) {
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		t       string
		tf      Timeframe
		session string
		want    string
	}{
		{"2026-12-23T14:30:00Z", TF1h, session.USEquities, "2026-12-23T14:30:00Z"}, // 9:30 in New York
		{"2026-12-23T15:29:00Z", TF1h, session.USEquities, "2026-12-23T14:30:00Z"},
		{"2026-12-23T20:59:00Z", TF1h, session.USEquities, "2026-12-23T20:30:00Z"}, // 15:30 to the 16:00 close
		{"2026-12-23T17:00:00Z", TF2h, session.USEquities, "2026-12-23T16:30:00Z"},
		{"2026-12-23T20:00:00Z", TF4h, session.USEquities, "2026-12-23T18:30:00Z"},
		{"2026-12-23T20:00:00Z", TF6h, session.USEquities, "2026-12-23T14:30:00Z"},
		{"2026-12-23T20:00:00Z", TF12h, session.USEquities, "2026-12-23T14:30:00Z"},
		{"2026-12-23T09:00:00Z", TF1h, session.USEquitiesExtended, "2026-12-23T08:30:00Z"},  // 4:00 pre-market is in the 3:30 bar
		{"2026-12-23T09:00:00Z", TF4h, session.USEquitiesExtended, "2026-12-23T06:30:00Z"},  // and the 1:30 one
		{"2026-12-23T09:00:00Z", TF12h, session.USEquitiesExtended, "2026-12-23T02:30:00Z"}, // 21:30 the day before
		{"2027-07-01T13:30:00Z", TF2h, session.USEquities, "2027-07-01T13:30:00Z"},          // 9:30 in daylight time
		{"2026-12-23T14:45:00Z", TF30m, session.USEquities, "2026-12-23T14:30:00Z"},         // under an hour, the clock
		{"2026-12-23T14:45:00Z", TF1h, "24x7", "2026-12-23T14:00:00Z"},
	} {
		if got := barOpen(at(tc.t), tc.tf, tc.session); !got.Equal(at(tc.want)) {
			t.Errorf("barOpen(%s, %s, %s) = %s, want %s", tc.t, tc.tf, tc.session, got.Format(time.RFC3339), tc.want)
		}
	}
}
