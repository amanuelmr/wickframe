// SPDX-License-Identifier: AGPL-3.0-only

package coinbase

import (
	"testing"
	"time"
)

func TestASilentStreamIsTreatedAsDisconnectedWithin30s_NFRREL02(t *testing.T) {
	if got := New(Options{}).silence; got <= 0 || got > 30*time.Second {
		t.Errorf("default silence timeout = %v, want at most 30 s", got)
	}
}
