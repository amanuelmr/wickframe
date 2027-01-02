// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/amanuelmr/wickframe/internal/platform/race"
)

// limitMemory caps the worker's address space at what it maps now plus
// limit, so the kernel refuses the mapping that would pass it and the Go
// runtime ends the worker. The race detector maps terabytes of shadow
// memory, so a race build sets no limit.
func limitMemory(limit uint64) error {
	if race.Enabled {
		return nil
	}
	now, err := mapped()
	if err != nil {
		return err
	}
	return syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: now + limit, Max: now + limit}) //nolint:wrapcheck // Main says what failed
}

// mapped returns the worker's virtual memory size.
func mapped() (uint64, error) {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return 0, err //nolint:wrapcheck // Main says what failed
	}
	defer f.Close() //nolint:errcheck // read-only
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "VmSize:"); ok {
			kb, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
			return kb << 10, err //nolint:wrapcheck // Main says what failed
		}
	}
	return 0, fmt.Errorf("no VmSize in /proc/self/status")
}
