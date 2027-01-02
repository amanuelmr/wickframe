// SPDX-License-Identifier: AGPL-3.0-only

package runtime

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"go.starlark.net/starlark"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// Limits bound what an instance may do. Exceeding one disables it.
type Limits struct {
	StepsPerBar     uint64 // the steps of step() for one bar
	StepsPerHistory uint64 // the steps of one CloseAll
	StateValues     int    // the values the state holds after each bar; a string counts one per 16 bytes
}

// DefaultLimits are the limits of ADR-0018.
var DefaultLimits = Limits{StepsPerBar: 100_000, StepsPerHistory: 2_000_000_000, StateValues: 10_000}

// Instance is a script computing its plots with some params. It implements
// indicator.Indicator: Update runs step() on a copy of the state. After an
// error it is disabled and its outputs are NaN.
type Instance struct {
	lim     Limits
	plots   int
	th      *starlark.Thread
	step    starlark.Callable
	state   starlark.Value
	bars    ring[marketdata.Candle]
	forming *marketdata.Candle
	tas     []*ta
	started bool // the top level has run
	err     error
}

var nanOutput = indicator.Output{math.NaN(), math.NaN(), math.NaN(), math.NaN(), math.NaN()}

// New runs the script's top level with params, which must satisfy its
// descriptor, and calls its init().
func (s *Script) New(params indicator.Params, lim Limits) (*Instance, error) {
	in := &Instance{lim: lim, plots: len(s.Plots), th: &starlark.Thread{Name: "script"}}
	in.bars.keep = s.Lookback
	in.th.SetMaxExecutionSteps(compileSteps)
	env := &env{in: in, params: params}
	globals, err := s.prog.Init(in.th, env.predeclared())
	if err != nil {
		return nil, placed(err)
	}
	globals.Freeze()
	in.started = true
	in.step = globals["step"].(starlark.Callable)
	in.th.SetMaxExecutionSteps(in.th.ExecutionSteps() + lim.StepsPerBar)
	if in.state, err = starlark.Call(in.th, globals["init"], nil, nil); err != nil {
		return nil, in.explain(err)
	}
	if _, err := in.copyState(in.state, false); err != nil {
		return nil, err
	}
	return in, nil
}

// value converts a resolved param to what a script sees.
func (in *Instance) value(v any) (starlark.Value, error) {
	switch v := v.(type) {
	case int:
		return starlark.MakeInt(v), nil
	case float64:
		return starlark.Float(v), nil
	case indicator.Source:
		return &series{name: string(v), in: in, price: v}, nil
	}
	return nil, fmt.Errorf("param value %v", v)
}

// Err returns the error that disabled the instance, or nil.
func (in *Instance) Err() error { return in.err }

// Cancel disables the instance, stopping a step that is running.
func (in *Instance) Cancel(reason string) { in.th.Cancel(reason) }

// WarmUp implements indicator.Indicator: a script says nothing of its warm-up.
func (in *Instance) WarmUp() int { return 0 }

// Update implements indicator.Indicator.
func (in *Instance) Update(b marketdata.Candle) indicator.Output {
	if in.err != nil {
		return nanOutput
	}
	for _, t := range in.tas {
		t.forming = t.ind.Update(b)
	}
	state, err := in.copyState(in.state, true)
	if err != nil {
		in.err = err
		return nanOutput
	}
	in.forming = &b
	defer func() { in.forming = nil }()
	return in.call(state)
}

// Close implements indicator.Indicator.
func (in *Instance) Close(b marketdata.Candle) indicator.Output {
	if in.err != nil {
		return nanOutput
	}
	in.bars.push(b)
	for _, t := range in.tas {
		t.close(b)
	}
	out := in.call(in.state)
	if in.err == nil {
		_, in.err = in.copyState(in.state, false)
	}
	if in.err != nil {
		return nanOutput
	}
	return out
}

// CloseAll closes bars in order within the history budget and returns their
// outputs.
func (in *Instance) CloseAll(bars []marketdata.Candle) []indicator.Output {
	outs := make([]indicator.Output, len(bars))
	start := in.th.ExecutionSteps()
	for i, b := range bars {
		outs[i] = in.Close(b)
		if in.err == nil && in.th.ExecutionSteps()-start > in.lim.StepsPerHistory {
			in.err = &Error{Msg: fmt.Sprintf("took more than %d steps over one history", in.lim.StepsPerHistory)}
		}
		if in.err != nil {
			outs[i] = nanOutput
		}
	}
	return outs
}

func (in *Instance) call(state starlark.Value) indicator.Output {
	in.th.SetMaxExecutionSteps(in.th.ExecutionSteps() + in.lim.StepsPerBar)
	v, err := starlark.Call(in.th, in.step, starlark.Tuple{state}, nil)
	if err != nil {
		in.err = in.explain(err)
		return nanOutput
	}
	values, ok := v.(starlark.Tuple)
	if !ok {
		values = starlark.Tuple{v}
	}
	if len(values) != in.plots {
		in.err = &Error{Msg: fmt.Sprintf("step returned %d values for %d plots", len(values), in.plots)}
		return nanOutput
	}
	out := nanOutput
	for i, x := range values {
		if x == starlark.None {
			continue
		}
		f, ok := starlark.AsFloat(x)
		if !ok {
			in.err = &Error{Msg: fmt.Sprintf("step returned a %s for plot %d, want a number or None", x.Type(), i+1)}
			return nanOutput
		}
		out[i] = f
	}
	return out
}

// explain turns an error of a call into the reason the instance stops.
func (in *Instance) explain(err error) error {
	var ee *starlark.EvalError
	if errors.As(err, &ee) && strings.HasPrefix(ee.Msg, "Starlark computation cancelled: ") {
		reason := strings.TrimPrefix(ee.Msg, "Starlark computation cancelled: ")
		if reason == "too many steps" {
			reason = fmt.Sprintf("took more than %d steps on one bar", in.lim.StepsPerBar)
		}
		return &Error{Msg: reason}
	}
	return placed(err)
}

func (in *Instance) length() int {
	n := in.bars.len()
	if in.forming != nil {
		n = min(n+1, in.bars.keep)
	}
	return n
}

// copyState checks the state holds only None, bools, numbers, strings,
// lists, tuples and dicts of at most lim.StateValues values, and returns a
// deep copy of it when clone is set.
func (in *Instance) copyState(v starlark.Value, clone bool) (starlark.Value, error) {
	n := 0
	var walk func(v starlark.Value) (starlark.Value, error)
	walk = func(v starlark.Value) (starlark.Value, error) {
		n++
		if s, ok := v.(starlark.String); ok {
			n += len(s) / 16
		}
		if n > in.lim.StateValues {
			return nil, &Error{Msg: fmt.Sprintf("the state holds more than %d values", in.lim.StateValues)}
		}
		switch v := v.(type) {
		case starlark.NoneType, starlark.Bool, starlark.Int, starlark.Float, starlark.String:
			return v, nil
		case *starlark.List:
			elems := make([]starlark.Value, v.Len())
			for i := range elems {
				e, err := walk(v.Index(i))
				if err != nil {
					return nil, err
				}
				elems[i] = e
			}
			if !clone {
				return v, nil
			}
			return starlark.NewList(elems), nil
		case starlark.Tuple:
			elems := make(starlark.Tuple, len(v))
			for i, x := range v {
				e, err := walk(x)
				if err != nil {
					return nil, err
				}
				elems[i] = e
			}
			return elems, nil
		case *starlark.Dict:
			d := starlark.NewDict(v.Len())
			for _, kv := range v.Items() {
				k, err := walk(kv[0])
				if err != nil {
					return nil, err
				}
				x, err := walk(kv[1])
				if err != nil {
					return nil, err
				}
				if clone {
					_ = d.SetKey(k, x) // the keys were hashable in v
				}
			}
			if !clone {
				return v, nil
			}
			return d, nil
		}
		return nil, &Error{Msg: "the state cannot hold a " + v.Type()}
	}
	return walk(v)
}

// snapshot is an instance's committed state.
type snapshot struct {
	state starlark.Value
	bars  ring[marketdata.Candle]
	tas   []taSnapshot
}

// String shows the snapshot's values, which its fields hold behind pointers.
func (s snapshot) String() string {
	return fmt.Sprintf("%s %v %+v", s.state, s.bars.buf, s.tas)
}

type taSnapshot struct {
	state indicator.State
	outs  []ring[float64]
}

// Snapshot implements indicator.Indicator.
func (in *Instance) Snapshot() indicator.State {
	s := snapshot{state: in.state, bars: in.bars.clone()}
	if in.err == nil {
		s.state, _ = in.copyState(in.state, true) // checked after the last bar
	}
	for _, t := range in.tas {
		ts := taSnapshot{state: t.ind.Snapshot()}
		for _, o := range t.outs {
			ts.outs = append(ts.outs, o.clone())
		}
		s.tas = append(s.tas, ts)
	}
	return s
}

// Restore implements indicator.Indicator. A disabled instance stays disabled.
func (in *Instance) Restore(st indicator.State) error {
	s, ok := st.(snapshot)
	if !ok || len(s.tas) != len(in.tas) {
		return indicator.ErrState
	}
	if in.err != nil {
		return nil //nolint:nilerr // the snapshot is fine; the instance has stopped
	}
	state, err := in.copyState(s.state, true)
	if err != nil {
		return err
	}
	in.state, in.bars = state, s.bars.clone()
	for i, t := range in.tas {
		if err := t.ind.Restore(s.tas[i].state); err != nil {
			return err //nolint:wrapcheck // the built-in's own error
		}
		for j := range t.outs {
			t.outs[j] = s.tas[i].outs[j].clone()
		}
	}
	return nil
}

// ring holds the newest keep values pushed.
type ring[T any] struct {
	buf  []T
	keep int
}

func (r *ring[T]) push(v T) {
	r.buf = append(r.buf, v)
	if len(r.buf) >= 2*r.keep {
		r.buf = append(make([]T, 0, 2*r.keep), r.buf[len(r.buf)-r.keep:]...)
	}
}

// at returns the value pushed k values before the newest.
func (r *ring[T]) at(k int) T { return r.buf[len(r.buf)-1-k] }

func (r *ring[T]) len() int { return min(len(r.buf), r.keep) }

func (r *ring[T]) clone() ring[T] {
	return ring[T]{buf: append(make([]T, 0, 2*r.keep), r.buf[len(r.buf)-r.len():]...), keep: r.keep}
}
