// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"
)

// ActionKind is what a corporate action does to an instrument's prices.
type ActionKind string

// The corporate actions bars are adjusted for (04-market-data §9).
const (
	Split    ActionKind = "split"
	Dividend ActionKind = "dividend"
)

// CorporateAction is a split or a cash dividend of an instrument.
type CorporateAction struct {
	// ExDate is the first trading day without it, YYYY-MM-DD in the
	// instrument's time zone.
	ExDate string
	Kind   ActionKind
	// Value is a split's ratio, the shares after one share before (4 for a
	// 4-for-1 split, 0.1 for a 1-for-10 reverse split), or a dividend's cash
	// per share, in the instrument's quote currency.
	Value float64
}

// CorporateActionRepository stores instruments' corporate actions.
type CorporateActionRepository interface {
	// CorporateActions returns an instrument's actions by ex-date.
	CorporateActions(ctx context.Context, instrumentID int32) ([]CorporateAction, error)
	// ReplaceCorporateActions replaces an instrument's actions with as.
	ReplaceCorporateActions(ctx context.Context, instrumentID int32, as []CorporateAction) error
}

// Adjustment is how bars are adjusted for corporate actions as they are read.
type Adjustment string

// The adjustments; the zero Adjustment is Raw.
const (
	Raw            Adjustment = ""
	SplitAdjusted  Adjustment = "split"
	SplitDividends Adjustment = "split_div"
)

// Check reports what is wrong with an action, for an import's report.
func (a CorporateAction) Check() error {
	if _, err := time.Parse(time.DateOnly, a.ExDate); err != nil {
		return fmt.Errorf("ex-date %q is not YYYY-MM-DD", a.ExDate)
	}
	if a.Kind != Split && a.Kind != Dividend {
		return fmt.Errorf("kind %q is not split or dividend", a.Kind)
	}
	if !(a.Value > 0) || math.IsInf(a.Value, 0) {
		return fmt.Errorf("value %v is not a positive number", a.Value)
	}
	return nil
}

// Merge combines the actions of one ex-date and kind, as a special dividend
// paid with a regular one: dividends add up and splits multiply. It returns
// them by ex-date and kind.
func Merge(as []CorporateAction) []CorporateAction {
	as = slices.Clone(as)
	slices.SortStableFunc(as, func(a, b CorporateAction) int {
		return cmp.Or(cmp.Compare(a.ExDate, b.ExDate), cmp.Compare(a.Kind, b.Kind))
	})
	var out []CorporateAction
	for _, a := range as {
		if n := len(out); n > 0 && out[n-1].ExDate == a.ExDate && out[n-1].Kind == a.Kind {
			if a.Kind == Split {
				out[n-1].Value *= a.Value
			} else {
				out[n-1].Value += a.Value
			}
			continue
		}
		out = append(out, a)
	}
	return out
}
