// SPDX-License-Identifier: AGPL-3.0-only

package alpaca

import (
	"testing"
	"time"
)

// A ping goes out every tick and fails after another, so a dead connection
// shows within two ticks.
func TestADeadStreamIsDetectedWithin30s_NFRREL02(t *testing.T) {
	if got := New(Options{}).tick; got <= 0 || 2*got > 30*time.Second {
		t.Errorf("default ping tick = %v, want a dead connection detected within 30 s", got)
	}
}
