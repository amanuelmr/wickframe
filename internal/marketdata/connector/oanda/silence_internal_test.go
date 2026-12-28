// SPDX-License-Identifier: AGPL-3.0-only

package oanda

import (
	"testing"
	"time"
)

// OANDA sends a heartbeat every 5 s, so the timeout must outlast a few.
func TestASilentStreamIsTreatedAsDisconnectedWithin30s_NFRREL02(t *testing.T) {
	if got := New(Options{}).silence; got <= 5*time.Second || got > 30*time.Second {
		t.Errorf("default silence timeout = %v, want above the 5 s heartbeat and at most 30 s", got)
	}
}
