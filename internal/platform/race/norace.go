// SPDX-License-Identifier: AGPL-3.0-only

//go:build !race

// Package race tells whether the race detector is on, as timing checks are
// meaningless under it.
package race

// Enabled tells whether the race detector is on.
const Enabled = false
