// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// ErrParams means params do not satisfy an indicator's descriptor.
var ErrParams = errors.New("invalid indicator params")

// ParamError says which param is unknown or invalid. It wraps ErrParams.
type ParamError struct {
	Param string
	Err   error
}

func (e *ParamError) Error() string { return "param " + e.Param + ": " + e.Err.Error() }

func (e *ParamError) Unwrap() []error { return []error{ErrParams, e.Err} }

// Descriptor is what the catalogue says about an indicator; the UI builds the
// indicator's settings from it.
type Descriptor struct {
	ID        string
	Name      string
	ShortName string
	Category  Category
	Params    []Param
	Outputs   []OutputDesc
	Pane      Pane
	Levels    []float64   // default horizontal guides
	Range     *[2]float64 // the fixed value range, if there is one
	WarmUp    func(Params) int
	// Settle is how many bars after the warm-up the outputs take to stop
	// depending on the bar the computation started at.
	Settle    func(Params) int
	Reference Reference
	// Version is bumped when output semantics change; saved layouts record it.
	Version int
}

// Category groups indicators in the catalogue.
type Category string

// The categories of the built-in indicators.
const (
	CategoryMovingAverage Category = "moving_average"
	CategoryMomentum      Category = "momentum"
	CategoryVolatility    Category = "volatility"
)

// Pane is where an indicator is drawn by default.
type Pane string

// PaneOverlay draws over the candles, and PaneSeparate in a pane of its own.
const (
	PaneOverlay  Pane = "overlay"
	PaneSeparate Pane = "separate"
)

// OutputDesc describes one output.
type OutputDesc struct {
	ID   string
	Kind OutputKind
}

// OutputKind is how an output is drawn.
type OutputKind string

// OutputLine is an output drawn as a line.
const OutputLine OutputKind = "line"

// Reference is what an indicator is verified against.
type Reference struct {
	TALib string // the TA-Lib function, if TA-Lib has it
	Doc   string // the formula page, relative to the repository root
}

// Param is one parameter of an indicator.
type Param struct {
	ID       string
	Title    string
	Kind     ParamKind
	Default  any     // int for ParamInt, float64 for ParamNumber, Source for ParamSource
	Min, Max float64 // bounds of a ParamInt or ParamNumber, inclusive
}

// ParamKind is a parameter's type.
type ParamKind string

// ParamInt is an integer within bounds, ParamNumber a number within bounds,
// and ParamSource one of Sources.
const (
	ParamInt    ParamKind = "integer"
	ParamNumber ParamKind = "number"
	ParamSource ParamKind = "source"
)

// Params are an indicator's resolved params: every param of its descriptor,
// as an int, a float64 or a Source.
type Params map[string]any

// Int returns the integer param id.
func (p Params) Int(id string) int { return p[id].(int) }

// Float returns the number param id.
func (p Params) Float(id string) float64 { return p[id].(float64) }

// Source returns the source param id.
func (p Params) Source(id string) Source { return p[id].(Source) }

// Resolve checks params against the descriptor and fills in defaults. A
// number may be an int or, as decoded from JSON, a whole float64; a source
// may be a Source or a string.
func (d Descriptor) Resolve(params map[string]any) (Params, error) {
	for k := range params {
		if !slices.ContainsFunc(d.Params, func(p Param) bool { return p.ID == k }) {
			return nil, &ParamError{k, errors.New("no such param")}
		}
	}
	out := make(Params, len(d.Params))
	for _, p := range d.Params {
		v, ok := params[p.ID]
		if !ok {
			out[p.ID] = p.Default
			continue
		}
		var err error
		if out[p.ID], err = p.resolve(v); err != nil {
			return nil, &ParamError{p.ID, err}
		}
	}
	return out, nil
}

func (p Param) resolve(v any) (any, error) {
	switch p.Kind {
	case ParamInt:
		var n int
		switch v := v.(type) {
		case int:
			n = v
		case float64:
			if v != math.Trunc(v) || v < math.MinInt32 || v > math.MaxInt32 {
				return nil, fmt.Errorf("%v is not an integer", v)
			}
			n = int(v)
		default:
			return nil, fmt.Errorf("%v is not an integer", v)
		}
		if float64(n) < p.Min || float64(n) > p.Max {
			return nil, fmt.Errorf("%d is outside [%v, %v]", n, p.Min, p.Max)
		}
		return n, nil
	case ParamNumber:
		var x float64
		switch v := v.(type) {
		case int:
			x = float64(v)
		case float64:
			x = v
		default:
			return nil, fmt.Errorf("%v is not a number", v)
		}
		if x < p.Min || x > p.Max {
			return nil, fmt.Errorf("%v is outside [%v, %v]", x, p.Min, p.Max)
		}
		return x, nil
	case ParamSource:
		var s Source
		switch v := v.(type) {
		case Source:
			s = v
		case string:
			s = Source(v)
		}
		if !slices.Contains(Sources, s) {
			return nil, fmt.Errorf("%v is not a source", v)
		}
		return s, nil
	}
	return nil, fmt.Errorf("unknown param kind %q", p.Kind)
}

// ParamsSchema returns the params as a JSON Schema object.
func (d Descriptor) ParamsSchema() map[string]any {
	props := make(map[string]any, len(d.Params))
	for _, p := range d.Params {
		props[p.ID] = p.Schema()
	}
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
}

// Schema returns the param as a JSON Schema.
func (p Param) Schema() map[string]any {
	s := map[string]any{"title": p.Title, "default": p.Default}
	switch p.Kind {
	case ParamInt:
		s["type"], s["minimum"], s["maximum"] = "integer", p.Min, p.Max
	case ParamNumber:
		s["type"], s["minimum"], s["maximum"] = "number", p.Min, p.Max
	case ParamSource:
		s["type"], s["enum"] = "string", Sources
	}
	return s
}

// settle returns the bars n after which a starting state weighted by
// (1−alpha)^n counts for less than 1e-12, so a recursive indicator smoothing
// with alpha has forgotten where it started.
func settle(alpha float64) int {
	if alpha >= 1 {
		return 0
	}
	return int(math.Ceil(math.Log(1e-12) / math.Log1p(-alpha)))
}
