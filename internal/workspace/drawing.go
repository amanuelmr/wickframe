// SPDX-License-Identifier: AGPL-3.0-only

package workspace

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// ErrVersionMismatch is returned when a change was made to a drawing version
// that is no longer the stored one, or to a drawing that no longer exists.
var ErrVersionMismatch = errors.New("version mismatch")

// ValidationError reports one invalid input field, located as in the API
// ("body.upserts[2].anchors").
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// Tool is a kind of drawing.
type Tool string

// The drawing tools, with the anchors each takes.
const (
	TrendLine      Tool = "trend_line"
	Ray            Tool = "ray"
	HorizontalLine Tool = "horizontal_line"
	VerticalLine   Tool = "vertical_line"
	Rectangle      Tool = "rectangle"
	FibRetracement Tool = "fib_retracement"
	Text           Tool = "text"
	// ParallelChannel is a line through the first two anchors and its parallel
	// through the third.
	ParallelChannel Tool = "parallel_channel"
	// FibExtension projects the move from the first anchor to the second from
	// the third.
	FibExtension Tool = "fib_extension"
	// Position is a trade: entry, target and stop. It is long when the target
	// is above the entry.
	Position   Tool = "position"
	PriceRange Tool = "price_range"
	DateRange  Tool = "date_range"
)

var anchorCounts = map[Tool]int{
	TrendLine: 2, Ray: 2, HorizontalLine: 1, VerticalLine: 1, Rectangle: 2, FibRetracement: 2, Text: 1,
	ParallelChannel: 3, FibExtension: 3, Position: 3, PriceRange: 2, DateRange: 2,
}

// Limits from the API contract.
const (
	MaxText    = 500
	MaxChanges = 500
	MaxWidth   = 4
	// SchemaVersion is the version of the anchors and style a drawing is
	// written with (10-frontend §4).
	SchemaVersion int32 = 1
)

// Colours a drawing may use: the chart's ink or one of its series colours,
// named by token so a drawing follows the theme.
var colours = []string{"ink", "series-1", "series-2", "series-3", "series-4", "series-5", "series-6"}

// Anchor is a point in time (Unix ms UTC) and price, never a pixel or a bar
// index (FR-CHART-07).
type Anchor struct {
	T int64   `json:"t"`
	P float64 `json:"p"`
}

// Style is how a drawing is drawn. Levels are a Fibonacci retracement's or
// extension's.
type Style struct {
	Color  string    `json:"color"`
	Width  int       `json:"width"`
	Dash   bool      `json:"dash"`
	Levels []float64 `json:"levels,omitempty"`
}

// Drawing is a user's drawing on an instrument's chart.
type Drawing struct {
	ID         id.ID
	Instrument string
	Tool       Tool
	Anchors    []Anchor
	Style      Style
	Text       string
	V          int32
	Z          int32
	Locked     bool
	Hidden     bool
	Version    int32
	UpdatedAt  int64 // Unix ms UTC
}

// Change creates, updates or deletes one drawing. Version is the stored
// version it was made to, 0 for a new drawing.
type Change struct {
	Drawing Drawing
	Delete  bool
	Version int32
}

// DrawingRepository stores drawings.
type DrawingRepository interface {
	// Drawings returns the drawings of an owner's layout on an instrument, by
	// z then ID, or on every instrument, by instrument first, when instrument
	// is empty.
	Drawings(ctx context.Context, owner, layout id.ID, instrument string) ([]Drawing, error)
	// ApplyDrawings makes every change to a layout's drawings or none: it
	// returns ErrNotFound if the layout is not the owner's, or
	// ErrVersionMismatch if a change was made to a version not stored.
	ApplyDrawings(ctx context.Context, owner, layout id.ID, changes []Change) error
}

// Repository stores layouts and their drawings.
type Repository interface {
	LayoutRepository
	DrawingRepository
	WatchlistRepository
	ShareRepository
}

// Service implements the layout, drawing, watchlist and sharing use cases.
type Service struct {
	repo       DrawingRepository
	layouts    LayoutRepository
	watchlists WatchlistRepository
	shares     ShareRepository
	clock      clock.Clock
	events     func(Event)
}

// NewService returns a Service.
func NewService(repo Repository, clk clock.Clock) *Service {
	return &Service{repo: repo, layouts: repo, watchlists: repo, shares: repo, clock: clk}
}

// OnChange calls f after each change to a layout, its drawings or its shares.
func (s *Service) OnChange(f func(Event)) { s.events = f }

// Drawings returns the drawings on an instrument of a layout a user owns or
// that is shared with them, or ErrNotFound.
func (s *Service) Drawings(ctx context.Context, user, layout id.ID, instrument string) ([]Drawing, error) {
	owner, _, err := s.access(ctx, KindLayout, layout, user, AccessRead)
	if err != nil {
		return nil, err
	}
	ds, err := s.repo.Drawings(ctx, owner, layout, instrument)
	if err != nil {
		return nil, fmt.Errorf("drawings %s: %w", instrument, err)
	}
	return ds, nil
}

// Apply makes the changes to the drawings on an instrument of a layout a user
// owns or may edit, all or none, and returns its drawings on it afterwards
// and its owner.
func (s *Service) Apply(ctx context.Context, user, layout id.ID, instrument string, changes []Change) ([]Drawing, id.ID, error) {
	if source, symbol, ok := strings.Cut(instrument, ":"); !ok || source == "" || symbol == "" {
		return nil, id.ID{}, &ValidationError{Field: "body.instrument", Message: "must be an instrument key like binance:BTCUSDT"}
	}
	if len(changes) > MaxChanges {
		return nil, id.ID{}, &ValidationError{Field: "body", Message: fmt.Sprintf("must have at most %d changes", MaxChanges)}
	}
	owner, _, err := s.access(ctx, KindLayout, layout, user, AccessEdit)
	if err != nil {
		return nil, id.ID{}, err
	}
	now := s.clock.Now().UnixMilli()
	for i := range changes {
		c := &changes[i]
		c.Drawing.Instrument = instrument
		if c.Delete {
			continue
		}
		if err := validate(c.Drawing, fmt.Sprintf("body.upserts[%d]", i)); err != nil {
			return nil, id.ID{}, err
		}
		c.Drawing.Version = c.Version + 1
		c.Drawing.UpdatedAt = now
	}
	if err := s.repo.ApplyDrawings(ctx, owner, layout, changes); err != nil {
		return nil, id.ID{}, fmt.Errorf("apply drawings %s: %w", instrument, err)
	}
	s.publish(Event{Kind: KindLayout, Resource: layout, What: "drawings", Instrument: instrument})
	ds, err := s.repo.Drawings(ctx, owner, layout, instrument)
	if err != nil {
		return nil, id.ID{}, fmt.Errorf("drawings %s: %w", instrument, err)
	}
	return ds, owner, nil
}

func validate(d Drawing, at string) error {
	want, ok := anchorCounts[d.Tool]
	if !ok {
		return &ValidationError{Field: at + ".tool", Message: "unknown tool"}
	}
	if len(d.Anchors) != want {
		return &ValidationError{Field: at + ".anchors", Message: fmt.Sprintf("%s takes %d anchors", d.Tool, want)}
	}
	for _, a := range d.Anchors {
		if math.IsNaN(a.P) || math.IsInf(a.P, 0) {
			return &ValidationError{Field: at + ".anchors", Message: "prices must be finite"}
		}
	}
	if !slices.Contains(colours, d.Style.Color) {
		return &ValidationError{Field: at + ".style.color", Message: "must be ink or series-1 to series-6"}
	}
	if d.Style.Width < 1 || d.Style.Width > MaxWidth {
		return &ValidationError{Field: at + ".style.width", Message: fmt.Sprintf("must be between 1 and %d", MaxWidth)}
	}
	for _, l := range d.Style.Levels {
		if math.IsNaN(l) || math.IsInf(l, 0) {
			return &ValidationError{Field: at + ".style.levels", Message: "must be finite"}
		}
	}
	if utf8.RuneCountInString(d.Text) > MaxText {
		return &ValidationError{Field: at + ".text", Message: fmt.Sprintf("must be at most %d characters", MaxText)}
	}
	if d.V != SchemaVersion {
		return &ValidationError{Field: at + ".v", Message: fmt.Sprintf("must be %d", SchemaVersion)}
	}
	return nil
}
