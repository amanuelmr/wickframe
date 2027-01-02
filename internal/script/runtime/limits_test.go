// SPDX-License-Identifier: AGPL-3.0-only

package runtime_test

import (
	"math"
	"runtime/metrics"
	"strings"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/script/runtime"
)

// adversarial is a script whose step() body is body, with state init.
func adversarial(init, body string) string {
	return "indicator(title = \"a\")\nplot(\"v\")\ndef init():\n    return " + init + "\ndef step(s):\n" + body + "\n    return 0.0\n"
}

func heapBytes() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// Each adversarial script is disabled with its reason, no later than the
// bar it breaks a limit on, and no one step grows the heap by more than
// what the size checks allow.
func TestAdversarialScriptsAreDisabled(t *testing.T) {
	lim := runtime.DefaultLimits
	lim.StepsPerHistory, lim.StateValues = 5_000_000, 1000
	bars := dataset(t, "normal")[:2000]
	for _, c := range []struct{ name, init, body, reason string }{
		{"endless loop", "{}", "    for i in range(2147483647):\n        pass", "steps on one bar"},
		{"state grows every bar", `{"h": []}`, "    s[\"h\"].append(1.0)", "state holds more than"},
		{"big string in state", `{"h": []}`, "    s[\"h\"].append(\"x\" * 10000)", "state holds more than"},
		{"deeply nested state", `{"h": None}`, "    x = []\n    for i in range(2000):\n        x = [x]\n    s[\"h\"] = x", "state holds more than"},
		{"one huge list", "{}", "    x = [0.0] * 100000000", "cannot build"},
		{"list of a range", "{}", "    x = list(range(1 << 30))", "cannot build"},
		{"largest repeat Starlark allows", "{}", "    x = [0.0] * (1 << 30 - 1)", "cannot build"},
		{"string doubling", "{}", "    t = \"x\"\n    for i in range(64):\n        t = t + t", "cannot build"},
		{"list doubling in place", "{}", "    t = [0.0]\n    for i in range(64):\n        t += t", "cannot build"},
		{"list doubling by repeat", "{}", "    t = [0.0]\n    for i in range(64):\n        t *= 2", "cannot build"},
		{"recursion", "{}", "    f = lambda: f()\n    f()", "called recursively"},
		{"a function in state", `{"f": None}`, "    s[\"f\"] = step", "cannot hold a function"},
		{"history budget", "{}", "    for i in range(5000):\n        pass", "steps over one history"},
		{"wrong plot count", "{}", "    return (1.0, 2.0)", "2 values for 1 plots"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := adversarial(c.init, c.body)
			s, err := runtime.Compile(src)
			if err != nil {
				if !strings.Contains(err.Error(), c.reason) {
					t.Fatalf("Compile = %v, want %q", err, c.reason)
				}
				return
			}
			in, err := s.New(nil, lim)
			if err != nil {
				t.Fatal(err)
			}
			before := heapBytes()
			outs := in.CloseAll(bars)
			if after := heapBytes(); after > before+64<<20 {
				t.Errorf("the heap grew %d MiB", (after-before)>>20)
			}
			if in.Err() == nil || !strings.Contains(in.Err().Error(), c.reason) {
				t.Fatalf("Err = %v, want %q", in.Err(), c.reason)
			}
			if o := outs[len(outs)-1]; !math.IsNaN(o[0]) {
				t.Errorf("a disabled script's output = %v, want NaN", o)
			}
		})
	}
}

func TestCancelStopsARunningStep(t *testing.T) {
	in := instance(t, adversarial("{}", "    for i in range(50000):\n        pass"), runtime.DefaultLimits)
	in.Cancel("the worker's memory budget is exceeded")
	in.Close(dataset(t, "normal")[0])
	if in.Err() == nil || in.Err().Error() != "the worker's memory budget is exceeded" {
		t.Errorf("Err = %v", in.Err())
	}
}

func FuzzCompile(f *testing.F) {
	for _, name := range []string{"sma", "ema", "rsi", "bbands", "ta"} {
		f.Add(source(f, name))
	}
	bars := dataset(f, "normal")[:20]
	f.Fuzz(func(t *testing.T, src string) {
		s, err := runtime.Compile(src)
		if err != nil {
			return
		}
		p, err := s.Descriptor("script:fuzz", 1).Resolve(nil)
		if err != nil {
			t.Fatalf("a compiled script's defaults are refused: %v", err)
		}
		in, err := s.New(p, runtime.DefaultLimits)
		if err != nil {
			return
		}
		for _, b := range bars {
			in.Update(b)
			in.Close(b)
		}
	})
}

func FuzzStep(f *testing.F) {
	f.Add(100.0, 101.0, 99.0, 100.5, 10.0, int64(0))
	in := instance(f, source(f, "ta"), runtime.DefaultLimits)
	f.Fuzz(func(t *testing.T, o, h, l, c, v float64, dt int64) {
		for _, x := range []float64{o, h, l, c, v} {
			if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1e12 {
				return
			}
		}
		b := marketdata.Candle{TF: marketdata.TF1m, T: 60_000 * (1 + dt&0xffff), O: o, H: max(o, h, l, c), L: min(o, h, l, c), C: c, V: v}
		a, z := in.Update(b), in.Update(b)
		if !same(a, z) {
			t.Fatalf("Update is not idempotent: %v then %v", a, z)
		}
		if got := in.Close(b); !same(got, a) {
			t.Fatalf("Close = %v, Update = %v", got, a)
		}
	})
}

func same(a, b indicator.Output) bool {
	for i := range a {
		if math.Float64bits(a[i]) != math.Float64bits(b[i]) {
			return false
		}
	}
	return true
}

// BenchmarkScript reports each script's cost per bar over 100,000 bars.
func BenchmarkScript(b *testing.B) {
	data := dataset(b, "normal")
	bars := make([]marketdata.Candle, 100_000)
	for i := range bars {
		bars[i] = data[i%len(data)]
		bars[i].T = int64(i) * 60_000
	}
	for _, name := range []string{"sma", "ema", "rsi", "bbands", "ta"} {
		b.Run(name, func(b *testing.B) {
			src := source(b, name)
			for b.Loop() {
				instance(b, src, runtime.DefaultLimits).CloseAll(bars)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(bars)), "ns/bar")
		})
	}
}
