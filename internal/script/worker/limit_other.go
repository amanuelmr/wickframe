// SPDX-License-Identifier: AGPL-3.0-only

//go:build !linux && !windows

package worker

// limitMemory does nothing: macOS enforces no limit on a process's memory,
// so the worker's own watch and the size checks of the runtime bound it.
func limitMemory(uint64) error { return nil }
