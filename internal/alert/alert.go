// SPDX-License-Identifier: AGPL-3.0-only

package alert

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Errors an alert use case can fail with.
var (
	ErrNotFound        = errors.New("not found")
	ErrVersionMismatch = errors.New("version mismatch")
	// ErrUnknownChannel is a channel that is not the owner's.
	ErrUnknownChannel = errors.New("unknown channel")
)

// ValidationError reports one invalid input field, located as in the API
// (body.condition.a.indicator).
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// Policy is when an alert fires (07-alerts §2.1).
type Policy string

// Trigger policies.
const (
	Once            Policy = "once"
	OncePerBar      Policy = "once_per_bar"
	OncePerBarClose Policy = "once_per_bar_close"
	EveryTime       Policy = "every_time"
)

// MinRearm is the shortest re-arm interval of an every_time alert.
const MinRearm = 10 * time.Second

// Op is what a condition checks.
type Op string

// Conditions on the subject A (FR-ALERT-01, 02).
const (
	CrossesAbove  Op = "crosses_above"  // A crosses above B
	CrossesBelow  Op = "crosses_below"  // A crosses below B
	Crosses       Op = "crosses"        // A crosses B either way
	GreaterThan   Op = "greater_than"   // A > B
	LessThan      Op = "less_than"      // A < B
	EntersChannel Op = "enters_channel" // A moves into B ≤ A ≤ Upper
	ExitsChannel  Op = "exits_channel"  // A moves out of it
	MovesUp       Op = "moves_up_pct"   // A is up Percent % on Bars closed bars ago
	MovesDown     Op = "moves_down_pct" // A is down Percent % on Bars closed bars ago
)

// OperandKind is what an operand reads.
type OperandKind string

// Operand kinds.
const (
	Price     OperandKind = "price"     // the bar's close, or the last trade on a forming bar
	Indicator OperandKind = "indicator" // an indicator output, from the engine charts use (ADR-0010)
	Value     OperandKind = "value"     // a constant
	// Line is a straight line through two points, from the earlier one on,
	// as a condition on a drawing compares with (FR-ALERT-03).
	Line OperandKind = "line"
)

// Point is a point in time (Unix ms UTC) and price.
type Point struct {
	T int64   `json:"t"`
	P float64 `json:"p"`
}

// At returns the line's value at t, or NA before its first point.
func (o Operand) At(t int64) Num {
	a, b := o.Line[0], o.Line[1]
	if t < a.T {
		return NA
	}
	return Num(a.P + (b.P-a.P)*float64(t-a.T)/float64(b.T-a.T))
}

// Operand is one side of a condition.
type Operand struct {
	Kind      OperandKind    `json:"kind"`
	Value     float64        `json:"value,omitempty"`
	Indicator string         `json:"indicator,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
	Output    string         `json:"output,omitempty"`
	Line      []Point        `json:"line,omitempty"`
}

// DrawingRef names a drawing of a layout.
type DrawingRef struct {
	Layout id.ID `json:"layout"`
	ID     id.ID `json:"id"`
}

// Condition is a structured condition, as the UI builds it (03 §4).
type Condition struct {
	Op      Op       `json:"op"`
	A       Operand  `json:"a"`
	B       *Operand `json:"b,omitempty"`     // compared with, crossed, or the channel's lower bound
	Upper   *Operand `json:"upper,omitempty"` // the channel's upper bound
	Percent float64  `json:"percent,omitempty"`
	Bars    int      `json:"bars,omitempty"` // how many closed bars back a move is measured from
	// Drawing is the drawing B and Upper follow: they change when it moves,
	// and the alert is deleted with it.
	Drawing *DrawingRef `json:"drawing,omitempty"`
}

// Shape is a drawing's tool and anchors.
type Shape struct {
	Tool   string
	Points []Point
}

// Draw sets c's B and Upper to compare with a drawing of shape s: a
// horizontal line's price, a trend line or ray from its first anchor on, or
// a rectangle's band from its left edge on.
func (c *Condition) Draw(s Shape) error {
	bad := func(msg string) error { return &ValidationError{Field: "body.condition.drawing", Message: msg} }
	line := func(a, b Point) *Operand {
		if b.T < a.T {
			a, b = b, a
		}
		return &Operand{Kind: Line, Line: []Point{a, b}}
	}
	switch s.Tool {
	case "horizontal_line", "trend_line", "ray":
		if c.Op != CrossesAbove && c.Op != CrossesBelow && c.Op != Crosses && c.Op != GreaterThan && c.Op != LessThan {
			return bad("a line takes a crossing or a comparison")
		}
		c.B = &Operand{Kind: Value, Value: s.Points[0].P}
		if s.Tool != "horizontal_line" {
			c.B = line(s.Points[0], s.Points[1])
		}
	case "rectangle":
		if c.Op != EntersChannel && c.Op != ExitsChannel {
			return bad("a rectangle takes entering or exiting it")
		}
		a, b := s.Points[0], s.Points[1]
		lo, hi := min(a.P, b.P), max(a.P, b.P)
		c.B, c.Upper = line(Point{a.T, lo}, Point{b.T, lo}), line(Point{a.T, hi}, Point{b.T, hi})
	default:
		return bad("must be a horizontal line, trend line, ray or rectangle")
	}
	return nil
}

// MaxBars is the longest window of a percentage move, in bars.
const MaxBars = 1000

// MaxName is the longest alert name, in characters.
const MaxName = 80

// MaxChannels is the most channels an alert notifies.
const MaxChannels = 10

// Alert is a condition on an instrument's timeframe that fires under a
// policy (03 §4).
type Alert struct {
	ID         id.ID
	Name       string
	Instrument string // instrument key, such as binance:BTCUSDT
	TF         marketdata.Timeframe
	Condition  Condition
	Policy     Policy
	Rearm      time.Duration // every_time only
	ExpiresAt  int64         // Unix ms UTC; 0 for never
	Enabled    bool          // false when paused, or a once alert that fired
	Channels   []id.ID       // the owner's channels to notify, besides the app
	Message    string        // the notification's template, or "" for the default
	Version    int32
	CreatedAt  int64 // Unix ms UTC
	UpdatedAt  int64
}

// validate checks a's fields, but not that its instrument exists.
func validate(a *Alert, now time.Time) error {
	a.Name = strings.TrimSpace(a.Name)
	if n := utf8.RuneCountInString(a.Name); n == 0 || n > MaxName || strings.ContainsFunc(a.Name, unicode.IsControl) {
		return &ValidationError{Field: "body.name", Message: fmt.Sprintf("must be 1 to %d characters, without control characters", MaxName)}
	}
	if source, symbol, ok := strings.Cut(a.Instrument, ":"); !ok || source == "" || symbol == "" {
		return &ValidationError{Field: "body.instrument", Message: "must be an instrument key like binance:BTCUSDT"}
	}
	switch a.Policy {
	case Once, OncePerBar, OncePerBarClose:
		a.Rearm = 0
	case EveryTime:
		if a.Rearm < MinRearm {
			return &ValidationError{Field: "body.rearmSeconds", Message: fmt.Sprintf("must be at least %d for every_time", int(MinRearm.Seconds()))}
		}
	default:
		return &ValidationError{Field: "body.policy", Message: "must be once, once_per_bar, once_per_bar_close or every_time"}
	}
	if a.ExpiresAt != 0 && a.ExpiresAt <= now.UnixMilli() {
		return &ValidationError{Field: "body.expiresAt", Message: "must be in the future"}
	}
	if err := notify.ParseTemplate(a.Message); err != nil {
		return &ValidationError{Field: "body.message", Message: err.Error()}
	}
	slices.SortFunc(a.Channels, func(x, y id.ID) int { return bytes.Compare(x[:], y[:]) })
	if a.Channels = slices.Compact(a.Channels); len(a.Channels) > MaxChannels {
		return &ValidationError{Field: "body.channels", Message: fmt.Sprintf("at most %d", MaxChannels)}
	}
	return validCondition(&a.Condition)
}

func validCondition(c *Condition) error {
	need := func(o *Operand, at string) error {
		if o == nil {
			return &ValidationError{Field: "body.condition." + at, Message: "is required for " + string(c.Op)}
		}
		return validOperand(o, "body.condition."+at)
	}
	if err := validOperand(&c.A, "body.condition.a"); err != nil {
		return err
	}
	switch c.Op {
	case CrossesAbove, CrossesBelow, Crosses, GreaterThan, LessThan:
		c.Upper, c.Percent, c.Bars = nil, 0, 0
		return need(c.B, "b")
	case EntersChannel, ExitsChannel:
		c.Percent, c.Bars = 0, 0
		if err := need(c.B, "b"); err != nil {
			return err
		}
		return need(c.Upper, "upper")
	case MovesUp, MovesDown:
		c.B, c.Upper = nil, nil
		if c.A.Kind != Price {
			return &ValidationError{Field: "body.condition.a.kind", Message: "a move is of the price"}
		}
		if !(c.Percent > 0) || math.IsInf(c.Percent, 0) {
			return &ValidationError{Field: "body.condition.percent", Message: "must be more than 0"}
		}
		if c.Bars < 1 || c.Bars > MaxBars {
			return &ValidationError{Field: "body.condition.bars", Message: fmt.Sprintf("must be 1 to %d", MaxBars)}
		}
		return nil
	}
	return &ValidationError{Field: "body.condition.op", Message: "unknown condition"}
}

func validOperand(o *Operand, at string) error {
	switch o.Kind {
	case Price:
		*o = Operand{Kind: Price}
	case Value:
		if math.IsNaN(o.Value) || math.IsInf(o.Value, 0) {
			return &ValidationError{Field: at + ".value", Message: "must be a finite number"}
		}
		*o = Operand{Kind: Value, Value: o.Value}
	case Indicator:
		d, ok := indicator.Builtins.Lookup(o.Indicator)
		if !ok {
			return &ValidationError{Field: at + ".indicator", Message: "unknown indicator"}
		}
		if _, err := d.Resolve(o.Params); err != nil {
			return &ValidationError{Field: at + ".params", Message: err.Error()}
		}
		var out *indicator.OutputDesc
		for i := range d.Outputs {
			if d.Outputs[i].ID == o.Output {
				out = &d.Outputs[i]
			}
		}
		switch {
		case out == nil:
			return &ValidationError{Field: at + ".output", Message: "is not an output of " + d.ID}
		case out.Shift != nil:
			return &ValidationError{Field: at + ".output", Message: "is drawn shifted from its bar, so an alert cannot use it"}
		}
		*o = Operand{Kind: Indicator, Indicator: o.Indicator, Params: o.Params, Output: o.Output}
	case Line:
		if len(o.Line) != 2 || o.Line[0].T >= o.Line[1].T || !finite(o.Line[0].P) || !finite(o.Line[1].P) {
			return &ValidationError{Field: at + ".line", Message: "must be two points of finite prices, the earlier first"}
		}
		*o = Operand{Kind: Line, Line: o.Line}
	default:
		return &ValidationError{Field: at + ".kind", Message: "must be price, indicator, value or line"}
	}
	return nil
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }
