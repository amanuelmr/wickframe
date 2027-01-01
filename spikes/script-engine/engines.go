// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"errors"
	"fmt"
	"math"

	"github.com/dop251/goja"
	starlarkmath "go.starlark.net/lib/math"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// bars is the price history a script reads, with the cursor at the bar being
// computed. Scripts see each field as a series where s[0] is the current bar
// and s[k] is k bars back, and len(s) is the number of bars so far.
type bars struct {
	open, high, low, close, volume []float64
	i                              int
}

func (b *bars) at(d []float64, k int) float64 {
	if k < 0 || k > b.i {
		return math.NaN()
	}
	return d[b.i-k]
}

// runner evaluates a compiled script for the bar at the cursor.
type runner interface {
	step(out []float64) (int, error)
	// steps is the engine's execution-step count so far, or 0 if it has none.
	steps() uint64
	// cancel stops the running script from another goroutine.
	cancel(reason string)
}

type engine struct {
	name, ext string
	compile   func(src string, b *bars, stepBudget uint64) (runner, error)
}

var engines = []engine{
	{"starlark", ".star", compileStarlark},
	{"goja", ".js", compileGoja},
}

// starlark

type starSeries struct {
	b *bars
	d []float64
}

func (s starSeries) String() string        { return "series" }
func (s starSeries) Type() string          { return "series" }
func (s starSeries) Freeze()               {}
func (s starSeries) Truth() starlark.Bool  { return true }
func (s starSeries) Hash() (uint32, error) { return 0, errors.New("unhashable: series") }
func (s starSeries) Len() int              { return s.b.i + 1 }
func (s starSeries) Index(k int) starlark.Value {
	return starlark.Float(s.b.at(s.d, k))
}

type starRunner struct {
	th     *starlark.Thread
	fn     starlark.Callable
	args   starlark.Tuple
	budget uint64
}

func compileStarlark(src string, b *bars, budget uint64) (runner, error) {
	predeclared := starlark.StringDict{
		"open":   starSeries{b, b.open},
		"high":   starSeries{b, b.high},
		"low":    starSeries{b, b.low},
		"close":  starSeries{b, b.close},
		"volume": starSeries{b, b.volume},
		"nan":    starlark.Float(math.NaN()),
		"math":   starlarkmath.Module,
	}
	th := &starlark.Thread{Name: "script"}
	globals, err := starlark.ExecFileOptions(&syntax.FileOptions{}, th, "script.star", src, predeclared)
	if err != nil {
		return nil, err
	}
	init, ok1 := globals["init"].(starlark.Callable)
	fn, ok2 := globals["step"].(starlark.Callable)
	if !ok1 || !ok2 {
		return nil, errors.New("script must define init and step")
	}
	state, err := starlark.Call(th, init, nil, nil)
	if err != nil {
		return nil, err
	}
	return &starRunner{th: th, fn: fn, args: starlark.Tuple{state}, budget: budget}, nil
}

func (r *starRunner) step(out []float64) (int, error) {
	if r.budget > 0 {
		r.th.SetMaxExecutionSteps(r.th.ExecutionSteps() + r.budget)
	}
	v, err := starlark.Call(r.th, r.fn, r.args, nil)
	if err != nil {
		return 0, err
	}
	t, ok := v.(starlark.Tuple)
	if !ok || len(t) > len(out) {
		return 0, fmt.Errorf("step returned %s, want a tuple of up to %d floats", v.Type(), len(out))
	}
	for k, x := range t {
		f, ok := starlark.AsFloat(x)
		if !ok {
			return 0, fmt.Errorf("plot %d is %s, want a number", k, x.Type())
		}
		out[k] = f
	}
	return len(t), nil
}

func (r *starRunner) steps() uint64        { return r.th.ExecutionSteps() }
func (r *starRunner) cancel(reason string) { r.th.Cancel(reason) }

// goja

type jsSeries struct {
	b *bars
	d []float64
	v *goja.Runtime
}

func (s jsSeries) Len() int                 { return s.b.i + 1 }
func (s jsSeries) Get(k int) goja.Value     { return s.v.ToValue(s.b.at(s.d, k)) }
func (s jsSeries) Set(int, goja.Value) bool { return false }
func (s jsSeries) SetLen(int) bool          { return false }

type jsRunner struct {
	vm    *goja.Runtime
	fn    goja.Callable
	state goja.Value
}

var jsIndex = [...]string{"0", "1", "2", "3", "4"}

func compileGoja(src string, b *bars, _ uint64) (runner, error) {
	vm := goja.New()
	vm.SetMaxCallStackSize(1000)
	for name, d := range map[string][]float64{"open": b.open, "high": b.high, "low": b.low, "close": b.close, "volume": b.volume} {
		if err := vm.Set(name, vm.NewDynamicArray(jsSeries{b, d, vm})); err != nil {
			return nil, err
		}
	}
	if err := vm.Set("nan", math.NaN()); err != nil {
		return nil, err
	}
	if _, err := vm.RunScript("script.js", src); err != nil {
		return nil, err
	}
	init, ok1 := goja.AssertFunction(vm.Get("init"))
	fn, ok2 := goja.AssertFunction(vm.Get("step"))
	if !ok1 || !ok2 {
		return nil, errors.New("script must define init and step")
	}
	state, err := init(goja.Undefined())
	if err != nil {
		return nil, err
	}
	return &jsRunner{vm: vm, fn: fn, state: state}, nil
}

func (r *jsRunner) step(out []float64) (int, error) {
	v, err := r.fn(goja.Undefined(), r.state)
	if err != nil {
		return 0, err
	}
	o, ok := v.(*goja.Object)
	if !ok {
		return 0, fmt.Errorf("step returned %v, want an array of up to %d numbers", v, len(out))
	}
	n := int(o.Get("length").ToInteger())
	if n > len(out) {
		return 0, fmt.Errorf("step returned %d plots, want up to %d", n, len(out))
	}
	for k := range n {
		out[k] = o.Get(jsIndex[k]).ToFloat()
	}
	return n, nil
}

func (r *jsRunner) steps() uint64        { return 0 }
func (r *jsRunner) cancel(reason string) { r.vm.Interrupt(reason) }
