// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"testing"
	"time"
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
		if got := NextBarT(jan31, tf); got != want {
			t.Errorf("NextBarT(%s) = %d, want %d", tf, got, want)
		}
	}
	feb := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	if got := NextBarT(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), TF1M); got != feb {
		t.Errorf("NextBarT(1M of January) = %d, want February 1, %d", got, feb)
	}
}
