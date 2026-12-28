// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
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

// ParseAdjustment reads an adjustment as the API names it: raw, or empty,
// split and split_div.
func ParseAdjustment(s string) (Adjustment, bool) {
	switch a := Adjustment(s); a {
	case "raw", Raw:
		return Raw, true
	case SplitAdjusted, SplitDividends:
		return a, true
	}
	return Raw, false
}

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

// actionColumns are the columns of a file of corporate actions.
var actionColumns = []string{"ex_date", "kind", "value"}

// ReadActions reads a CSV of corporate actions with the columns ex_date,
// kind and value (docs/guide/importing.md). An error names the line.
func ReadActions(r io.Reader) ([]CorporateAction, error) {
	c := csv.NewReader(r)
	c.FieldsPerRecord = len(actionColumns)
	head, err := c.Read()
	if err != nil {
		return nil, fmt.Errorf("line 1: %w", err)
	}
	if !slices.Equal(head, actionColumns) {
		return nil, fmt.Errorf("line 1: the header is %q, want %s", strings.Join(head, ","), strings.Join(actionColumns, ","))
	}
	var out []CorporateAction
	for {
		rec, err := c.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		line, _ := c.FieldPos(0)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		v, err := feed.ParseDecimal(rec[2])
		a := CorporateAction{ExDate: rec[0], Kind: ActionKind(rec[1]), Value: v}
		if err == nil {
			err = a.Check()
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		out = append(out, a)
	}
}
