// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"errors"
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// MaxOutputs is the most outputs an indicator may declare; Ichimoku's five
// lines are the most a planned built-in needs.
const MaxOutputs = 5

// Output holds an indicator's values for one bar, in the order of its
// descriptor's outputs. Invalid values, and the slots past the declared
// outputs, are NaN.
type Output [MaxOutputs]float64

// Indicator is a streaming indicator: Close for each closed bar in order
// computes history and live data alike.
type Indicator interface {
	// Update returns the output for the forming bar b without changing
	// committed state, so it may be called any number of times per bar.
	Update(b marketdata.Candle) Output
	// Close commits bar b and returns its output, which equals Update(b).
	Close(b marketdata.Candle) Output
	// WarmUp is the number of leading bars whose outputs are NaN.
	WarmUp() int
	// Snapshot returns a copy of the committed state that later Close calls
	// do not change.
	Snapshot() State
	// Restore replaces the committed state with a snapshot taken from an
	// indicator of the same type and params. It copies the snapshot, which
	// can be restored again.
	Restore(s State) error
}

// State is an indicator's committed state, opaque outside the indicator that
// took it.
type State any

// ErrState means a snapshot came from another kind of indicator or other
// params.
var ErrState = errors.New("snapshot does not match the indicator")

var nan = math.NaN()

// output returns an Output whose first value is v and whose others are NaN.
func output(v float64) Output {
	return Output{v, nan, nan, nan, nan}
}
