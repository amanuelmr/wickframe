// SPDX-License-Identifier: AGPL-3.0-only

// Command script-engine runs the ADR-0018 spike: it measures Starlark and goja
// on the same indicator scripts and adversarial scripts, runs goja's known
// crash inputs in child processes, and prints the results as Markdown.
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed scripts
var scripts embed.FS

var (
	indicators  = []string{"sma", "ema", "rsi", "bands"}
	adversarial = []string{"loop", "grow", "double", "bigalloc", "recurse"}
)

// The caps under test (ADR-0018): a step budget per bar (Starlark only, as
// goja has no step counter), and a watchdog that cancels a script whose call
// runs too long or whose heap growth passes the soft cap, and exits the
// process at the hard cap, standing in for the child-process OS limit.
const (
	stepBudget = 10_000
	callBudget = 100 * time.Millisecond
	softCap    = 64 << 20
	hardCap    = 1 << 30
	exitHard   = 3
)

func main() {
	n := flag.Int("bars", 100_000, "bars per run")
	flag.Parse()
	switch flag.Arg(0) {
	case "adversarial":
		runAdversarial(flag.Arg(1), flag.Arg(2), *n)
		return
	case "crash":
		runCrash(flag.Arg(1))
		return
	}
	b := randomWalk(*n)
	fmt.Printf("# Script engine spike\n\n%s, %s/%s, %d CPUs, %s\n\n", time.Now().UTC().Format(time.DateOnly), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), versions())
	agreement(b)
	performance(b)
	steps(b)
	adversarialTable()
	crashTable()
}

func source(name, ext string) string {
	p, err := scripts.ReadFile("scripts/" + name + ext)
	if err != nil {
		panic(err)
	}
	return string(p)
}

func randomWalk(n int) *bars {
	r := rand.New(rand.NewPCG(1, 2))
	b := &bars{}
	p := 100.0
	for range n {
		o := p
		p *= math.Exp(r.NormFloat64() * 0.01)
		hi, lo := max(o, p)*(1+r.Float64()*0.005), min(o, p)*(1-r.Float64()*0.005)
		b.open, b.high, b.low, b.close = append(b.open, o), append(b.high, hi), append(b.low, lo), append(b.close, p)
		b.volume = append(b.volume, 1000+r.Float64()*1000)
	}
	return b
}

func versions() string {
	bi, _ := debug.ReadBuildInfo()
	var v []string
	for _, d := range bi.Deps {
		if d.Path == "go.starlark.net" || d.Path == "github.com/dop251/goja" {
			v = append(v, d.Path+" "+d.Version)
		}
	}
	return runtime.Version() + ", " + strings.Join(v, ", ")
}

// run computes every bar and returns the plots, bar by bar.
func run(e engine, name string, b *bars) ([][]float64, []uint64) {
	b.i = 0
	r, err := e.compile(source(name, e.ext), b, 0)
	if err != nil {
		panic(fmt.Sprint(e.name, " ", name, ": ", err))
	}
	plots := make([][]float64, len(b.close))
	perBar := make([]uint64, len(b.close))
	out := make([]float64, 5)
	for i := range b.close {
		b.i = i
		before := r.steps()
		k, err := r.step(out)
		if err != nil {
			panic(fmt.Sprint(e.name, " ", name, ": ", err))
		}
		plots[i] = append([]float64(nil), out[:k]...)
		perBar[i] = r.steps() - before
	}
	return plots, perBar
}

func agreement(b *bars) {
	fmt.Print("## Agreement\n\nLargest difference between the engines' plots over all bars, NaN equal to NaN.\n\n| Script | Max abs diff |\n|---|---|\n")
	for _, name := range indicators {
		s, _ := run(engines[0], name, b)
		g, _ := run(engines[1], name, b)
		d := 0.0
		for i := range s {
			for k := range s[i] {
				x, y := s[i][k], g[i][k]
				if math.IsNaN(x) != math.IsNaN(y) {
					d = math.Inf(1)
				} else if !math.IsNaN(x) {
					d = max(d, math.Abs(x-y))
				}
			}
		}
		fmt.Printf("| %s | %g |\n", name, d)
	}
	fmt.Println()
}

func performance(b *bars) {
	fmt.Printf("## Time and allocations per bar\n\nEach run computes all %d bars after compiling the script; compile and init time is listed separately.\n\n", len(b.close))
	fmt.Print("| Script | Engine | ns/bar | allocs/bar | B/bar | compile+init µs |\n|---|---|---|---|---|---|\n")
	n := float64(len(b.close))
	out := make([]float64, 5)
	for _, name := range indicators {
		for _, e := range engines {
			src := source(name, e.ext)
			res := testing.Benchmark(func(tb *testing.B) {
				for tb.Loop() {
					tb.StopTimer()
					b.i = 0
					r, err := e.compile(src, b, 0)
					if err != nil {
						panic(err)
					}
					tb.StartTimer()
					for i := range b.close {
						b.i = i
						if _, err := r.step(out); err != nil {
							panic(err)
						}
					}
				}
			})
			t := time.Now()
			const reps = 100
			for range reps {
				b.i = 0
				if _, err := e.compile(src, b, 0); err != nil {
					panic(err)
				}
			}
			compile := time.Since(t) / reps
			fmt.Printf("| %s | %s | %.0f | %.1f | %.0f | %.0f |\n", name, e.name, float64(res.NsPerOp())/n,
				float64(res.AllocsPerOp())/n, float64(res.AllocedBytesPerOp())/n, float64(compile.Microseconds()))
		}
	}
	fmt.Println()
}

func steps(b *bars) {
	const warm = 100
	fmt.Printf("## Starlark steps per bar\n\nSteps from bar %d on, after every script's warm-up, and the largest step count of any bar. goja has no step counter.\n\n", warm)
	fmt.Print("| Script | min | max | max over all bars |\n|---|---|---|---|\n")
	for _, name := range indicators {
		_, st := run(engines[0], name, b)
		lo, hi, all := uint64(math.MaxUint64), uint64(0), uint64(0)
		for i, s := range st {
			all = max(all, s)
			if i >= warm {
				lo, hi = min(lo, s), max(hi, s)
			}
		}
		fmt.Printf("| %s | %d | %d | %d |\n", name, lo, hi, all)
	}
	fmt.Println()
}

type advResult struct {
	Bars    int    `json:"bars"`
	PeakMiB uint64 `json:"peak_mib"`
	StopMs  int64  `json:"stop_ms"`
	Outcome string `json:"outcome"`
}

func heap() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// runAdversarial runs one adversarial script under the caps and prints the
// result as JSON. It runs in a child process, so a script that defeats the
// caps takes down only the child.
func runAdversarial(engineName, name string, n int) {
	var e engine
	for _, x := range engines {
		if x.name == engineName {
			e = x
		}
	}
	b := randomWalk(n)
	r, err := e.compile(source("adversarial/"+name, e.ext), b, stepBudget)
	if err != nil {
		panic(err)
	}
	runtime.GC()
	base := heap()
	var peak, callStart, ran atomic.Int64
	start := time.Now()
	res := advResult{}
	report := func() {
		res.Bars = int(ran.Load())
		res.PeakMiB = uint64(peak.Load()) >> 20
		res.StopMs = time.Since(start).Milliseconds()
		_ = json.NewEncoder(os.Stdout).Encode(res)
	}
	go func() {
		cancelled := false
		for range time.Tick(time.Millisecond) {
			h0 := heap()
			h := int64(h0 - min(base, h0))
			if h > peak.Load() {
				peak.Store(h)
			}
			switch {
			case h > hardCap:
				res.Outcome = "process exited at the hard cap"
				report()
				os.Exit(exitHard)
			case cancelled:
			case h > softCap:
				r.cancel("heap budget exceeded")
				cancelled = true
			case time.Since(time.Unix(0, callStart.Load())) > callBudget:
				r.cancel("time budget exceeded")
				cancelled = true
			}
		}
	}()
	out := make([]float64, 5)
	for i := range b.close {
		b.i = i
		ran.Store(int64(i + 1))
		callStart.Store(time.Now().UnixNano())
		_, err := r.step(out)
		if h0 := heap(); int64(h0-min(base, h0)) > peak.Load() {
			peak.Store(int64(h0 - min(base, h0)))
		}
		if err != nil {
			res.Outcome = firstLine(err.Error())
			break
		}
	}
	if res.Outcome == "" {
		res.Outcome = "finished all bars"
	}
	report()
}

// child runs this binary with args and returns its stdout, exit code and the
// first fatal line of its stderr.
func child(args ...string) (string, int, string) {
	cmd := exec.Command(os.Args[0], args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, _ := cmd.Output()
	fatal := ""
	for l := range strings.SplitSeq(stderr.String(), "\n") {
		if strings.HasPrefix(l, "fatal error") || strings.HasPrefix(l, "panic:") || strings.HasPrefix(l, "runtime:") {
			fatal = l
			break
		}
	}
	return strings.TrimSpace(string(out)), cmd.ProcessState.ExitCode(), fatal
}

func adversarialTable() {
	fmt.Printf("## Adversarial scripts under the caps\n\nCaps: Starlark step budget %d per bar; watchdog every 1 ms cancels a call after %s or at %d MiB heap growth, and exits the process at %d MiB. Each script runs in its own child process.\n\n",
		stepBudget, callBudget, softCap>>20, hardCap>>20)
	fmt.Print("| Script | Engine | Stopped by | Bars run | Peak heap growth MiB | Time to stop ms |\n|---|---|---|---|---|---|\n")
	for _, name := range adversarial {
		for _, e := range engines {
			out, code, fatal := child("adversarial", e.name, name)
			var r advResult
			if err := json.Unmarshal([]byte(out), &r); err != nil || (code != 0 && code != exitHard) {
				fmt.Printf("| %s | %s | process died (exit %d): %s | | | |\n", name, e.name, code, fatal)
				continue
			}
			fmt.Printf("| %s | %s | %s | %d | %d | %d |\n", name, e.name, strings.ReplaceAll(r.Outcome, "|", "/"), r.Bars, r.PeakMiB, r.StopMs)
		}
	}
	fmt.Println()
}
