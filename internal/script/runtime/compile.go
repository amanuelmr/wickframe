// SPDX-License-Identifier: AGPL-3.0-only

package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/amanuelmr/wickframe/internal/indicator"
)

// Script limits that do not depend on the host.
const (
	MaxSource       = 64 << 10
	DefaultLookback = 2000
	MaxLookback     = 5000
	maxParams       = 20
	// compileSteps bounds the top-level code, which runs when a script is
	// compiled and for every instance.
	compileSteps = 1_000_000
)

// Error is a script error at a line and column of its source, or at line 0
// when it has no place there.
type Error struct {
	Line, Col int
	Msg       string
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.Msg
	}
	return fmt.Sprintf("%d:%d: %s", e.Line, e.Col, e.Msg)
}

// Declaration is what a script's top level declares: how it is drawn, its
// params and its plots, which become its indicator descriptor.
type Declaration struct {
	Title    string
	Pane     indicator.Pane
	Lookback int
	Params   []indicator.Param
	Plots    []indicator.OutputDesc
}

// UnmarshalJSON implements json.Unmarshaler, restoring the Go types of the
// params' defaults that JSON loses.
func (d *Declaration) UnmarshalJSON(b []byte) error {
	type plain Declaration
	if err := json.Unmarshal(b, (*plain)(d)); err != nil {
		return err //nolint:wrapcheck // the caller says what it was reading
	}
	for i, p := range d.Params {
		switch v := p.Default.(type) {
		case float64:
			if p.Kind == indicator.ParamInt {
				d.Params[i].Default = int(v)
			}
		case string:
			d.Params[i].Default = indicator.Source(v)
		}
	}
	return nil
}

// Descriptor returns the indicator descriptor of a script stored as id at
// version. Its outputs settle within its lookback.
func (d Declaration) Descriptor(id string, version int) indicator.Descriptor {
	lookback := d.Lookback
	return indicator.Descriptor{
		ID: id, Name: d.Title, ShortName: d.Title, Category: indicator.CategoryScript,
		Params: d.Params, Outputs: d.Plots, Pane: d.Pane, Version: version,
		WarmUp: func(indicator.Params) int { return 0 },
		Settle: func(indicator.Params) int { return lookback },
	}
}

// Script is a compiled script.
type Script struct {
	Declaration
	prog *starlark.Program
}

var fileOptions = &syntax.FileOptions{}

// Compile parses and checks src and runs its top level to read what it
// declares.
func Compile(src string) (*Script, error) {
	if len(src) > MaxSource {
		return nil, &Error{Msg: fmt.Sprintf("the script is longer than %d KiB", MaxSource>>10)}
	}
	f, err := fileOptions.Parse("script.star", src, 0)
	if err != nil {
		return nil, placed(err)
	}
	if err := check(f); err != nil {
		return nil, err
	}
	guard(f)
	prog, err := starlark.FileProgram(f, predeclaredNames.Has)
	if err != nil {
		return nil, placed(err)
	}
	s := &Script{prog: prog}
	env := &env{declare: &s.Declaration}
	th := &starlark.Thread{Name: "compile"}
	th.SetMaxExecutionSteps(compileSteps)
	globals, err := prog.Init(th, env.predeclared())
	if err != nil {
		return nil, placed(err)
	}
	if s.Title == "" {
		return nil, &Error{Line: 1, Col: 1, Msg: `declare the script with indicator(title = "...")`}
	}
	if len(s.Plots) == 0 {
		return nil, &Error{Line: 1, Col: 1, Msg: `declare at least one plot, such as plot("value")`}
	}
	for _, name := range []string{"init", "step"} {
		if _, ok := globals[name].(*starlark.Function); !ok {
			return nil, &Error{Line: 1, Col: 1, Msg: "define a function " + name}
		}
	}
	return s, nil
}

// placed turns a Starlark error into an Error at its position in the script.
func placed(err error) error {
	var (
		se syntax.Error
		rl resolve.ErrorList
		ee *starlark.EvalError
		e  *Error
	)
	switch {
	case errors.As(err, &e):
		return e
	case errors.As(err, &se):
		return &Error{Line: int(se.Pos.Line), Col: int(se.Pos.Col), Msg: se.Msg}
	case errors.As(err, &rl):
		return &Error{Line: int(rl[0].Pos.Line), Col: int(rl[0].Pos.Col), Msg: rl[0].Msg}
	case errors.As(err, &ee):
		msg := ee.Msg
		var inner *Error
		if errors.As(ee.Unwrap(), &inner) {
			msg = inner.Msg
		}
		for i := len(ee.CallStack) - 1; i >= 0; i-- {
			if p := ee.CallStack[i].Pos; p.Filename() == "script.star" {
				return &Error{Line: int(p.Line), Col: int(p.Col), Msg: msg}
			}
		}
		return &Error{Msg: msg}
	}
	return &Error{Msg: err.Error()}
}

// methods are the attributes a script may use: the list and dict methods
// that cannot grow a value by more than what they are given, the string
// methods that cannot grow one at all, and the functions of math and ta.
var methods = func() map[string]bool {
	m := map[string]bool{}
	for _, name := range strings.Fields(`append clear index insert pop remove get items keys popitem setdefault
		update values count endswith find format lower lstrip rstrip startswith strip upper`) {
		m[name] = true
	}
	for _, name := range mathModule.AttrNames() {
		m[name] = true
	}
	for _, d := range indicator.Builtins.Descriptors() {
		m[d.ID] = true
	}
	return m
}()

// check refuses attributes a script may not use and names that could hide
// the checked operations.
func check(f *syntax.File) error {
	var err error
	syntax.Walk(f, func(n syntax.Node) bool {
		if err != nil {
			return false
		}
		switch n := n.(type) {
		case *syntax.DotExpr:
			if !methods[n.Name.Name] {
				err = &Error{Line: int(n.Name.NamePos.Line), Col: int(n.Name.NamePos.Col), Msg: "scripts cannot use ." + n.Name.Name}
			}
		case *syntax.Ident:
			if strings.HasPrefix(n.Name, "__") {
				err = &Error{Line: int(n.NamePos.Line), Col: int(n.NamePos.Col), Msg: "names cannot start with __"}
			}
		}
		return true
	})
	return err
}

// guard routes the + and * of the script, and their augmented assignments,
// through the checked operations, so one step cannot build a string or list
// larger than maxElems: Starlark's own checks allow 2^30 elements in one
// repeat, 16 GiB for a list. An operation with an operand that can only be a
// float is left alone, as it cannot build either, which keeps the loops of
// numeric code at full speed.
func guard(f *syntax.File) {
	bound := boundNames(f)
	var isFloat func(e syntax.Expr) bool
	isFloat = func(e syntax.Expr) bool {
		switch e := e.(type) {
		case *syntax.Literal:
			return e.Token == syntax.FLOAT
		case *syntax.ParenExpr:
			return isFloat(e.X)
		case *syntax.UnaryExpr:
			return (e.Op == syntax.MINUS || e.Op == syntax.PLUS) && isFloat(e.X)
		case *syntax.BinaryExpr:
			return e.Op == syntax.SLASH || (e.Op == syntax.PLUS || e.Op == syntax.MINUS || e.Op == syntax.STAR) && (isFloat(e.X) || isFloat(e.Y))
		case *syntax.IndexExpr:
			x, ok := e.X.(*syntax.Ident)
			return ok && slices.Contains(prices, indicator.Source(x.Name)) && !bound[x.Name]
		}
		return false
	}
	call := func(fn string, x, y syntax.Expr) syntax.Expr {
		if fn == "" || isFloat(x) || isFloat(y) {
			return nil
		}
		return &syntax.CallExpr{Fn: &syntax.Ident{Name: fn}, Args: []syntax.Expr{x, y}}
	}
	var expr func(e *syntax.Expr)
	exprs := func(es []syntax.Expr) {
		for i := range es {
			expr(&es[i])
		}
	}
	expr = func(e *syntax.Expr) {
		switch x := (*e).(type) {
		case *syntax.BinaryExpr:
			expr(&x.X)
			expr(&x.Y)
			if c := call(ops[x.Op], x.X, x.Y); c != nil {
				*e = c
			}
		case *syntax.UnaryExpr:
			if x.X != nil {
				expr(&x.X)
			}
		case *syntax.CallExpr:
			expr(&x.Fn)
			exprs(x.Args)
		case *syntax.IndexExpr:
			expr(&x.X)
			expr(&x.Y)
		case *syntax.SliceExpr:
			for _, p := range []*syntax.Expr{&x.X, &x.Lo, &x.Hi, &x.Step} {
				if *p != nil {
					expr(p)
				}
			}
		case *syntax.DotExpr:
			expr(&x.X)
		case *syntax.ParenExpr:
			expr(&x.X)
		case *syntax.ListExpr:
			exprs(x.List)
		case *syntax.TupleExpr:
			exprs(x.List)
		case *syntax.DictExpr:
			exprs(x.List)
		case *syntax.DictEntry:
			expr(&x.Key)
			expr(&x.Value)
		case *syntax.CondExpr:
			expr(&x.Cond)
			expr(&x.True)
			expr(&x.False)
		case *syntax.Comprehension:
			expr(&x.Body)
			for _, c := range x.Clauses {
				switch c := c.(type) {
				case *syntax.ForClause:
					expr(&c.X)
				case *syntax.IfClause:
					expr(&c.Cond)
				}
			}
		case *syntax.LambdaExpr:
			expr(&x.Body)
		}
	}
	var stmts func([]syntax.Stmt)
	stmts = func(ss []syntax.Stmt) {
		for _, s := range ss {
			switch s := s.(type) {
			case *syntax.AssignStmt:
				expr(&s.RHS)
				if c := call(ops[s.Op], s.LHS, s.RHS); c != nil {
					s.Op, s.RHS = syntax.EQ, c
				}
			case *syntax.ExprStmt:
				expr(&s.X)
			case *syntax.ReturnStmt:
				if s.Result != nil {
					expr(&s.Result)
				}
			case *syntax.IfStmt:
				expr(&s.Cond)
				stmts(s.True)
				stmts(s.False)
			case *syntax.ForStmt:
				expr(&s.X)
				stmts(s.Body)
			case *syntax.DefStmt:
				exprs(s.Params)
				stmts(s.Body)
			}
		}
	}
	stmts(f.Stmts)
}

// ops are the checked operation of each guarded operator.
var ops = map[syntax.Token]string{syntax.PLUS: "__add", syntax.STAR: "__mul", syntax.PLUS_EQ: "__iadd", syntax.STAR_EQ: "__mul"}

// boundNames returns the names the script binds anywhere, by assignment,
// definition, parameter or loop.
func boundNames(f *syntax.File) map[string]bool {
	bound := map[string]bool{}
	var bind func(e syntax.Expr)
	bind = func(e syntax.Expr) {
		switch e := e.(type) {
		case *syntax.Ident:
			bound[e.Name] = true
		case *syntax.TupleExpr:
			for _, x := range e.List {
				bind(x)
			}
		case *syntax.ListExpr:
			for _, x := range e.List {
				bind(x)
			}
		case *syntax.ParenExpr:
			bind(e.X)
		case *syntax.BinaryExpr: // a parameter with a default
			bind(e.X)
		case *syntax.UnaryExpr: // *args, **kwargs
			if e.X != nil {
				bind(e.X)
			}
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.AssignStmt:
			bind(n.LHS)
		case *syntax.DefStmt:
			bound[n.Name.Name] = true
			for _, p := range n.Params {
				bind(p)
			}
		case *syntax.LambdaExpr:
			for _, p := range n.Params {
				bind(p)
			}
		case *syntax.ForStmt:
			bind(n.Vars)
		case *syntax.ForClause:
			bind(n.Vars)
		case *syntax.LoadStmt:
			for _, id := range n.To {
				bound[id.Name] = true
			}
		}
		return true
	})
	return bound
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
