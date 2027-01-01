// SPDX-License-Identifier: AGPL-3.0-only

//go:build (linux || windows) && !race

package worker

import (
	"strings"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// With its watch off, a worker that runs a script past its memory limit is
// ended by the operating system's limit (RLIMIT_AS on Linux, a job object on
// Windows), and only the worker: the host and other owners' workers go on. A
// script whose workers die twice is disabled.
func TestTheOperatingSystemEndsOnlyTheWorkerPastItsLimit(t *testing.T) {
	p := newPool(t, "nowatch")
	owner, other := id.New(time.Now()), id.New(time.Now())
	bystander := newRemote(t, p, other, source(t, "sma"), &disabledLog{})
	log := &disabledLog{}
	for death := 1; death <= deathsToDisable; death++ {
		r := newRemote(t, p, owner, adversarial(hog), log)
		r.CloseAll(bars(5))
		if r.failed == nil || !strings.Contains(r.failed.Error(), "exit status") {
			t.Fatalf("death %d: failed = %v, want the worker's exit", death, r.failed)
		}
		if death < deathsToDisable && (log.last() != "" || r.Failed() == nil) {
			t.Fatalf("death %d: disabled %q, Failed %v; want it failed, to be computed again", death, log.last(), r.Failed())
		}
	}
	if !strings.Contains(log.last(), "stopped twice") {
		t.Errorf("after %d deaths, disabled for %q", deathsToDisable, log.last())
	}
	if out := bystander.CloseAll(bars(20)); bystander.Failed() != nil || out[19][0] != out[19][0] {
		t.Errorf("another owner's worker: Failed = %v, output %v", bystander.Failed(), out[19])
	}
}
