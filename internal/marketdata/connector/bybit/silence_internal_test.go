// SPDX-License-Identifier: AGPL-3.0-only

package bybit

import (
	"testing"
	"time"
)

// Pongs keep a quiet stream's reads going, so the silence timeout alone
// decides how soon a dead one shows.
func TestASilentStreamIsTreatedAsDisconnectedWithin30s_NFRREL02(t *testing.T) {
	c := New(Options{})
	if c.silence <= c.ping || c.silence > 30*time.Second {
		t.Errorf("silence timeout %v with pings each %v, want pings inside it and it at most 30 s", c.silence, c.ping)
	}
}
