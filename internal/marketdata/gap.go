// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// GapReason is why a gap exists.
type GapReason string

// Gap reasons.
const (
	// GapDisconnect is a gap left while a series' stream was down.
	GapDisconnect GapReason = "disconnect"
	// GapSourceMissing is a range the source has no bars for, though it
	// should, or no longer keeps.
	GapSourceMissing GapReason = "source_missing"
)

// GapStatus is how far a gap's recovery has got.
type GapStatus string

// Gap statuses. A pending gap is open; the others are final.
const (
	GapPending       GapStatus = "pending"
	GapBackfilled    GapStatus = "backfilled"
	GapUnrecoverable GapStatus = "unrecoverable"
)

// Gap is a range of a series whose closed bars the store should hold and
// does not.
type Gap struct {
	ID id.ID
	Series
	Range
	Reason    GapReason
	Status    GapStatus
	UpdatedAt int64 // Unix ms
}

// GapRepository stores gaps.
type GapRepository interface {
	AddGap(ctx context.Context, g Gap) error
	// OpenGaps returns the pending gaps of a series, oldest first.
	OpenGaps(ctx context.Context, s Series) ([]Gap, error)
	// UnrecoverableGaps returns the unrecoverable gaps of a series that
	// overlap r, oldest first.
	UnrecoverableGaps(ctx context.Context, s Series, r Range) ([]Gap, error)
	// PendingGaps returns the pending gaps of every series, oldest first.
	PendingGaps(ctx context.Context) ([]Gap, error)
	// SetGapStatus sets a gap's status and update time, or returns
	// ErrNotFound.
	SetGapStatus(ctx context.Context, id id.ID, status GapStatus, at int64) error
}

// GapBetween reports whether one of gaps starts between bars opening at prev
// and t: then t is the first bar after a gap, and indicators start over there.
func GapBetween(gaps []Range, prev, t int64) bool {
	for _, g := range gaps {
		if prev < g.From && g.From < t {
			return true
		}
	}
	return false
}
