// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/amanuelmr/wickframe/internal/platform/race"
)

// baseline is what a worker commits before it runs a script, with room to
// spare.
const baseline = 64 << 20

// limitMemory puts the worker in a job object that lets it commit limit bytes
// plus its baseline, so Windows refuses the allocation that would pass it and
// the Go runtime ends the worker. The race detector's shadow memory would
// pass the limit, so a race build sets none.
func limitMemory(limit uint64) error {
	if race.Enabled {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err //nolint:wrapcheck // Main says what failed
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY},
		ProcessMemoryLimit:    uintptr(limit + baseline),
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err //nolint:wrapcheck // Main says what failed
	}
	return windows.AssignProcessToJobObject(job, windows.CurrentProcess()) //nolint:wrapcheck // Main says what failed
}
