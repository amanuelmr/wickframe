// SPDX-License-Identifier: AGPL-3.0-only

package runtime

import (
	"errors"
	"fmt"
	"math"
	"slices"

	starlarkmath "go.starlark.net/lib/math"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// One operation may build at most maxElems list, tuple or dict elements, or
// maxBytes bytes of string.
const (
	maxElems = 1 << 20
	maxBytes = 16 << 20
)

var mathModule = starlarkmath.Module

// env is what a script's top level sees: while it is compiled, it records
// the declarations; for an instance, it binds the params and builds the ta
// series.
type env struct {
	declare *Declaration
	in      *Instance
	params  indicator.Params
}

var predeclaredNames = (&env{declare: &Declaration{}}).predeclared()

// prices are the price series scripts read, as the sources indicators read.
var prices = append(slices.Clone(indicator.Sources), "volume")

func (e *env) predeclared() starlark.StringDict {
	d := starlark.StringDict{
		"indicator": starlark.NewBuiltin("indicator", e.indicator),
		"param":     starlark.NewBuiltin("param", e.param),
		"plot":      starlark.NewBuiltin("plot", e.plot),
		"ta":        &taModule{e},
		"nan":       starlark.Float(math.NaN()),
		"isnan":     starlark.NewBuiltin("isnan", isnan),
		"math":      mathModule,
		"__add":     starlark.NewBuiltin("+", add),
		"__iadd":    starlark.NewBuiltin("+=", iadd),
		"__mul":     starlark.NewBuiltin("*", mul),
	}
	for _, name := range []string{"list", "tuple", "dict", "sorted", "reversed", "enumerate", "zip"} {
		d[name] = checkedBuiltin(name)
	}
	for _, p := range prices {
		d[string(p)] = &series{name: string(p), in: e.in, price: p}
	}
	return d
}

func (e *env) indicator(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var title, pane string
	lookback := DefaultLookback
	pane = string(indicator.PaneOverlay)
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "title", &title, "pane?", &pane, "lookback?", &lookback); err != nil {
		return nil, err //nolint:wrapcheck // placed reports it
	}
	if e.declare == nil {
		return starlark.None, nil
	}
	switch {
	case e.declare.Title != "":
		return nil, errors.New("indicator() is called twice")
	case title == "" || len(title) > 100:
		return nil, errors.New("the title must have 1 to 100 characters")
	case pane != string(indicator.PaneOverlay) && pane != string(indicator.PaneSeparate):
		return nil, fmt.Errorf("pane must be %q or %q", indicator.PaneOverlay, indicator.PaneSeparate)
	case lookback < 1 || lookback > MaxLookback:
		return nil, fmt.Errorf("lookback must be 1 to %d bars", MaxLookback)
	}
	e.declare.Title, e.declare.Pane, e.declare.Lookback = title, indicator.Pane(pane), lookback
	return starlark.None, nil
}

func (e *env) param(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		pid, title string
		def        starlark.Value
		lo, hi     starlark.Value = starlark.None, starlark.None
	)
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "id", &pid, "default", &def, "title?", &title, "min?", &lo, "max?", &hi); err != nil {
		return nil, err //nolint:wrapcheck // placed reports it
	}
	if e.declare == nil {
		return e.in.value(e.params[pid])
	}
	if !idPattern.MatchString(pid) {
		return nil, fmt.Errorf("param id %q must be lower case letters, digits and _, starting with a letter", pid)
	}
	if slices.ContainsFunc(e.declare.Params, func(p indicator.Param) bool { return p.ID == pid }) || len(e.declare.Params) == maxParams {
		return nil, fmt.Errorf("param %q is declared twice, or is more than %d params", pid, maxParams)
	}
	p := indicator.Param{ID: pid, Title: cmpOr(title, pid)}
	bound := func(v starlark.Value, def float64) (float64, error) {
		if v == starlark.None {
			return def, nil
		}
		f, ok := starlark.AsFloat(v)
		if !ok {
			return 0, fmt.Errorf("param %q: min and max must be numbers", pid)
		}
		return f, nil
	}
	var err error
	switch v := def.(type) {
	case starlark.Int:
		n, ok := v.Int64()
		if !ok || n < math.MinInt32 || n > math.MaxInt32 {
			return nil, fmt.Errorf("param %q: the default is too large", pid)
		}
		p.Kind, p.Default = indicator.ParamInt, int(n)
		if p.Min, err = bound(lo, 0); err == nil {
			p.Max, err = bound(hi, 1_000_000)
		}
	case starlark.Float:
		p.Kind, p.Default = indicator.ParamNumber, float64(v)
		if p.Min, err = bound(lo, -1e9); err == nil {
			p.Max, err = bound(hi, 1e9)
		}
	case *series:
		if v.price == "volume" || v.price == "" {
			return nil, fmt.Errorf("param %q: a source param's default must be a price, such as close", pid)
		}
		p.Kind, p.Default = indicator.ParamSource, v.price
	default:
		return nil, fmt.Errorf("param %q: the default must be an int, a float or a price series", pid)
	}
	if err != nil {
		return nil, err
	}
	if _, err := (indicator.Descriptor{Params: []indicator.Param{p}}).Resolve(map[string]any{pid: p.Default}); err != nil {
		return nil, fmt.Errorf("param %q: the default is outside min and max", pid)
	}
	e.declare.Params = append(e.declare.Params, p)
	return def, nil
}

func (e *env) plot(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var pid string
	kind := string(indicator.OutputLine)
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "id", &pid, "kind?", &kind); err != nil {
		return nil, err //nolint:wrapcheck // placed reports it
	}
	if e.declare == nil {
		return starlark.None, nil
	}
	switch {
	case !idPattern.MatchString(pid):
		return nil, fmt.Errorf("plot id %q must be lower case letters, digits and _, starting with a letter", pid)
	case slices.ContainsFunc(e.declare.Plots, func(o indicator.OutputDesc) bool { return o.ID == pid }):
		return nil, fmt.Errorf("plot %q is declared twice", pid)
	case len(e.declare.Plots) == indicator.MaxOutputs:
		return nil, fmt.Errorf("a script has at most %d plots", indicator.MaxOutputs)
	case !slices.Contains([]indicator.OutputKind{indicator.OutputLine, indicator.OutputDots, indicator.OutputHistogram}, indicator.OutputKind(kind)):
		return nil, fmt.Errorf("plot kind must be line, dots or histogram")
	}
	e.declare.Plots = append(e.declare.Plots, indicator.OutputDesc{ID: pid, Kind: indicator.OutputKind(kind)})
	return starlark.None, nil
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func isnan(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x float64
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &x); err != nil {
		return nil, err //nolint:wrapcheck // placed reports it
	}
	return starlark.Bool(math.IsNaN(x)), nil
}

// checkedBuiltin is a universal builtin that refuses arguments longer than
// maxElems, so it cannot build a list of them in one step.
func checkedBuiltin(name string) *starlark.Builtin {
	fn := starlark.Universe[name]
	return starlark.NewBuiltin(name, func(th *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		for _, a := range args {
			if s, ok := a.(starlark.Sequence); ok && s.Len() > maxElems {
				return nil, errTooLarge
			}
		}
		return starlark.Call(th, fn, args, kwargs) //nolint:wrapcheck // placed reports it
	})
}

func add(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	x, y := args[0], args[1]
	if a, ok := x.(starlark.Float); ok {
		if b, ok := y.(starlark.Float); ok {
			return a + b, nil
		}
	}
	if n, limit := size(x); n > 0 {
		if m, _ := size(y); n+m > limit {
			return nil, errTooLarge
		}
	}
	return starlark.Binary(syntax.PLUS, x, y) //nolint:wrapcheck // placed reports it
}

// iadd is +=, which extends a list in place.
func iadd(th *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	l, ok := args[0].(*starlark.List)
	if !ok {
		return add(th, b, args, kwargs)
	}
	y, ok := args[1].(starlark.Iterable)
	if !ok {
		return nil, fmt.Errorf("unknown binary op: list += %s", args[1].Type())
	}
	if s, ok := y.(starlark.Sequence); ok && l.Len()+s.Len() > maxElems {
		return nil, errTooLarge
	}
	for _, v := range slices.Collect(starlark.Elements(y)) {
		if err := l.Append(v); err != nil {
			return nil, err //nolint:wrapcheck // placed reports it
		}
	}
	return l, nil
}

func mul(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	x, y := args[0], args[1]
	if a, ok := x.(starlark.Float); ok {
		if b, ok := y.(starlark.Float); ok {
			return a * b, nil
		}
	}
	for _, p := range [2][2]starlark.Value{{x, y}, {y, x}} {
		n, limit := size(p[0])
		k, ok := p[1].(starlark.Int)
		if n == 0 || !ok {
			continue
		}
		if r, ok := k.Int64(); !ok || r > limit || n*r > limit {
			return nil, errTooLarge
		}
	}
	return starlark.Binary(syntax.STAR, x, y) //nolint:wrapcheck // placed reports it
}

var errTooLarge = fmt.Errorf("a script cannot build a string longer than %d MiB or a list longer than %d elements at once", maxBytes>>20, maxElems)

// size returns the length of a string, bytes, list or tuple, and the most a
// value of its kind may hold.
func size(v starlark.Value) (n, limit int64) {
	switch v := v.(type) {
	case starlark.String:
		return int64(len(v)), maxBytes
	case starlark.Bytes:
		return int64(len(v)), maxBytes
	case *starlark.List:
		return int64(v.Len()), maxElems
	case starlark.Tuple:
		return int64(v.Len()), maxElems
	}
	return 0, 0
}

// series is a read-only series: x[0] is the current bar, x[k] the one k bars
// back, and len(x) how many bars it holds, up to the lookback plus one.
type series struct {
	name  string
	in    *Instance
	price indicator.Source // a price series
	ta    *ta              // or an output of a ta series
	out   int
}

func (s *series) String() string        { return s.name }
func (s *series) Type() string          { return "series" }
func (s *series) Freeze()               {}
func (s *series) Truth() starlark.Bool  { return true }
func (s *series) Hash() (uint32, error) { return 0, errors.New("unhashable type: series") }

func (s *series) Len() int {
	if s.in == nil {
		return 0
	}
	return s.in.length()
}

func (s *series) Index(k int) starlark.Value {
	in := s.in
	if s.ta != nil {
		return starlark.Float(s.ta.at(in, s.out, k))
	}
	var b marketdata.Candle
	if in.forming != nil {
		if k == 0 {
			b = *in.forming
		} else {
			b = in.bars.at(k - 1)
		}
	} else {
		b = in.bars.at(k)
	}
	if s.price == "volume" {
		return starlark.Float(b.V)
	}
	return starlark.Float(s.price.Price(b))
}

// taModule is ta: each attribute is a built-in indicator that a script's top
// level builds on a price series, as ta.ema(close, length = 20). It returns
// a series, or a tuple of series for an indicator of several outputs.
type taModule struct{ e *env }

func (m *taModule) String() string        { return "ta" }
func (m *taModule) Type() string          { return "module" }
func (m *taModule) Freeze()               {}
func (m *taModule) Truth() starlark.Bool  { return true }
func (m *taModule) Hash() (uint32, error) { return 0, errors.New("unhashable type: module") }

func (m *taModule) AttrNames() []string {
	ds := indicator.Builtins.Descriptors()
	names := make([]string, len(ds))
	for i, d := range ds {
		names[i] = d.ID
	}
	return names
}

func (m *taModule) Attr(name string) (starlark.Value, error) {
	d, ok := indicator.Builtins.Lookup(name)
	if !ok {
		return nil, nil
	}
	return starlark.NewBuiltin("ta."+name, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		return m.e.ta(d, args, kwargs)
	}), nil
}

func (e *env) ta(d indicator.Descriptor, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.in != nil && e.in.started {
		return nil, fmt.Errorf("ta.%s can only be called at the top level", d.ID)
	}
	params := map[string]any{}
	if len(args) > 1 {
		return nil, fmt.Errorf("ta.%s takes the source, then params by name", d.ID)
	}
	if len(args) == 1 {
		kwargs = append([]starlark.Tuple{{starlark.String("source"), args[0]}}, kwargs...)
	}
	for _, kv := range kwargs {
		k := string(kv[0].(starlark.String))
		switch v := kv[1].(type) {
		case starlark.Int:
			n, _ := v.Int64()
			params[k] = float64(n)
		case starlark.Float:
			params[k] = float64(v)
		case *series:
			if v.price == "" || v.price == "volume" {
				return nil, fmt.Errorf("ta.%s: %s must be a price, such as close", d.ID, k)
			}
			params[k] = string(v.price)
		default:
			return nil, fmt.Errorf("ta.%s: %s must be a number or a price", d.ID, k)
		}
	}
	p, err := d.Resolve(params)
	if err != nil {
		return nil, fmt.Errorf("ta.%s: %w", d.ID, err)
	}
	t := &ta{outs: make([]ring[float64], len(d.Outputs))}
	if e.in != nil {
		ind, err := indicator.Builtins.New(d.ID, p)
		if err != nil {
			return nil, fmt.Errorf("ta.%s: %w", d.ID, err)
		}
		t.ind = ind
		for i := range t.outs {
			t.outs[i].keep = e.in.bars.keep
		}
		e.in.tas = append(e.in.tas, t)
	}
	out := make(starlark.Tuple, len(d.Outputs))
	for i, o := range d.Outputs {
		out[i] = &series{name: "ta." + d.ID + "." + o.ID, in: e.in, ta: t, out: i}
	}
	if len(out) == 1 {
		return out[0], nil
	}
	return out, nil
}

// ta is a built-in indicator a script reads, with its outputs of the closed
// bars in its lookback and of the forming bar.
type ta struct {
	ind     indicator.Indicator
	outs    []ring[float64]
	forming indicator.Output
}

func (t *ta) at(in *Instance, out, k int) float64 {
	if in.forming != nil {
		if k == 0 {
			return t.forming[out]
		}
		k--
	}
	return t.outs[out].at(k)
}

func (t *ta) close(b marketdata.Candle) {
	o := t.ind.Close(b)
	for i := range t.outs {
		t.outs[i].push(o[i])
	}
}
