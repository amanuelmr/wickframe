// SPDX-License-Identifier: AGPL-3.0-only

package runtime_test

import (
	"bytes"
	"encoding/csv"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/indicatortest"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/script/runtime"
)

// dataset reads a dataset of the built-in indicators' reference fixtures.
func dataset(t testing.TB, name string) []marketdata.Candle {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../../testdata/indicators/datasets", name+".csv")) //nolint:gosec // a fixture path
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	bars := make([]marketdata.Candle, len(rows)-1)
	for i, r := range rows[1:] {
		var v [6]float64
		for j := range v {
			if v[j], err = strconv.ParseFloat(r[j], 64); err != nil {
				t.Fatal(err)
			}
		}
		bars[i] = marketdata.Candle{TF: marketdata.TF1m, T: int64(v[0]), O: v[1], H: v[2], L: v[3], C: v[4], V: v[5]}
	}
	return bars
}

func source(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".star")) //nolint:gosec // a fixture path
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func instance(t testing.TB, src string, lim runtime.Limits) *runtime.Instance {
	t.Helper()
	s, err := runtime.Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Descriptor("script:test", 1).Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.New(p, lim)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// The scripts of testdata compute what the built-in indicators of the same
// name compute, within the reference tolerance of 06-indicators §6.
func TestScripts_FRIND06_MatchTheBuiltIns(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"sma", "ema", "rsi", "bbands"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, ds := range []string{"normal", "flat", "gaps", "extreme", "tiny"} {
				bars := dataset(t, ds)
				got := instance(t, source(t, name), runtime.DefaultLimits).CloseAll(bars)
				want, err := indicator.Builtins.New(name, nil)
				if err != nil {
					t.Fatal(err)
				}
				for i, b := range bars {
					w := want.Close(b)
					for k := range w {
						g := got[i][k]
						scale := math.Abs(b.C)
						if name == "rsi" {
							scale = 1
						}
						if math.IsNaN(g) != math.IsNaN(w[k]) || math.Abs(g-w[k]) > 1e-9*max(scale, math.Abs(w[k])) {
							t.Fatalf("%s bar %d output %d = %v, want %v", ds, i, k, g, w[k])
						}
					}
				}
			}
		})
	}
}

func TestScripts_FRIND04_PathEquivalence(t *testing.T) {
	t.Parallel()
	bars := dataset(t, "gaps")[:600]
	for _, name := range []string{"sma", "ema", "rsi", "bbands", "ta"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := source(t, name)
			indicatortest.PathEquivalence(t, func() indicator.Indicator { return instance(t, src, runtime.DefaultLimits) }, bars)
		})
	}
}

func TestCompileReportsWhereTheScriptIsWrong(t *testing.T) {
	t.Parallel()
	head := "indicator(title = \"t\")\nplot(\"v\")\ndef init():\n    return {}\n"
	for _, c := range []struct {
		name, src string
		line      int
		msg       string
	}{
		{"syntax", head + "def step(s)\n    return 1\n", 6, "got newline"},
		{"undefined name", head + "def step(s):\n    return foo\n", 6, "undefined: foo"},
		{"no title", "plot(\"v\")\ndef init():\n    return {}\ndef step(s):\n    return 1\n", 1, "indicator(title"},
		{"no plot", "indicator(title = \"t\")\ndef init():\n    return {}\ndef step(s):\n    return 1\n", 1, "at least one plot"},
		{"no step", head, 1, "define a function step"},
		{"join", head + "def step(s):\n    return \",\".join([])\n", 6, "cannot use .join"},
		{"hidden name", head + "__mul = 1\ndef step(s):\n    return 1\n", 5, "cannot start with __"},
		{"plot twice", head + "plot(\"v\")\ndef step(s):\n    return 1\n", 5, "declared twice"},
		{"bad param", head + "n = param(\"n\", 5, min = 10)\ndef step(s):\n    return 1\n", 5, "outside min and max"},
		{"bad ta param", head + "e = ta.ema(close, length = 0)\ndef step(s):\n    return 1\n", 5, "length"},
		{"top level loop", head + "def spin():\n    for i in range(100000000):\n        pass\nspin()\ndef step(s):\n    return 1\n", 0, "too many steps"},
		{"too long", head + strings.Repeat("#", runtime.MaxSource), 0, "longer than"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := runtime.Compile(c.src)
			var e *runtime.Error
			if !errors.As(err, &e) || !strings.Contains(e.Msg, c.msg) || (c.line != 0 && e.Line != c.line) {
				t.Errorf("Compile = %v, want line %d and %q", err, c.line, c.msg)
			}
		})
	}
}

func TestDeclarationBecomesTheDescriptor(t *testing.T) {
	t.Parallel()
	s, err := runtime.Compile(source(t, "ta"))
	if err != nil {
		t.Fatal(err)
	}
	d := s.Descriptor("script:x", 3)
	if d.Name != "EMA cross" || d.Pane != indicator.PaneSeparate || d.Version != 3 || d.Settle(nil) != runtime.DefaultLookback ||
		len(d.Params) != 3 || d.Params[2].Kind != indicator.ParamSource || len(d.Outputs) != 2 || d.Outputs[0].Kind != indicator.OutputHistogram {
		t.Errorf("descriptor = %+v", d)
	}
	if _, err := d.Resolve(map[string]any{"fast": 600}); err == nil {
		t.Error("a param outside its bounds was accepted")
	}
}
