// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	scriptrt "github.com/amanuelmr/wickframe/internal/script/runtime"
)

// The test binary is also the worker: run with Command, its memory in MiB
// and "watch" or "nowatch", it serves on stdin and stdout.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == Command {
		mib, _ := strconv.Atoi(os.Args[2])
		run(uint64(mib)<<20, os.Args[3] == "watch") //nolint:gosec // the tests pass 256
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// hog builds 2.4 GiB in one bar, 8 MiB at a time, within the size checks.
const hog = "    x = [\"x\" * (1 << 23) for i in range(300)]"

// newPool runs workers of 256 MiB, with their watch on or not.
func newPool(t *testing.T, watch string) *Pool { //nolint:unparam // limit_test.go, built on Linux and Windows, passes "nowatch"
	t.Helper()
	p := NewPool(func() *exec.Cmd { return exec.CommandContext(t.Context(), os.Args[0], Command, "256", watch) }, scriptrt.DefaultLimits, //nolint:gosec // the test binary
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(p.Close)
	return p
}

func source(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../runtime/testdata", name+".star")) //nolint:gosec // a fixture path
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func bars(n int) []marketdata.Candle {
	out := make([]marketdata.Candle, n)
	p := 100.0
	for i := range out {
		o := p
		p += math.Sin(float64(i)/7) + 0.1*math.Cos(float64(i)/3)
		out[i] = marketdata.Candle{TF: marketdata.TF1m, T: int64(i) * 60_000, O: o, H: max(o, p) + 0.5, L: min(o, p) - 0.5, C: p, V: 10}
	}
	return out
}

// disabledLog records the reasons instances are disabled.
type disabledLog struct {
	mu      sync.Mutex
	reasons []string
}

func (d *disabledLog) add(reason string) {
	d.mu.Lock()
	d.reasons = append(d.reasons, reason)
	d.mu.Unlock()
}

func (d *disabledLog) last() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.reasons) == 0 {
		return ""
	}
	return d.reasons[len(d.reasons)-1]
}

func newRemote(t *testing.T, p *Pool, owner id.ID, src string, log *disabledLog) *Remote {
	t.Helper()
	s, err := scriptrt.Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	params, err := s.Descriptor("script:t", 1).Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	ind, err := p.New(owner, "key:"+src, src, params, log.add)
	if err != nil {
		t.Fatal(err)
	}
	return ind.(*Remote)
}

func adversarial(body string) string {
	return "indicator(title = \"a\")\nplot(\"v\")\ndef init():\n    return {}\ndef step(s):\n" + body + "\n    return 0.0\n"
}

func same(a, b indicator.Output) bool {
	for i := range a {
		if math.Float64bits(a[i]) != math.Float64bits(b[i]) {
			return false
		}
	}
	return true
}

// A script in a worker computes exactly what it computes in process, on
// every path: history in batches, live updates, and a snapshot restored.
func TestAWorkerComputesWhatTheRuntimeComputes(t *testing.T) {
	p := newPool(t, "watch")
	src := source(t, "ta")
	local, err := scriptrt.Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	params, _ := local.Descriptor("script:t", 1).Resolve(nil)
	want, err := local.New(params, scriptrt.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	r := newRemote(t, p, id.New(time.Now()), src, &disabledLog{})
	bs := bars(25_000)
	got := r.CloseAll(bs[:20_000])
	for i, b := range bs[:20_000] {
		if w := want.Close(b); !same(got[i], w) {
			t.Fatalf("bar %d = %v, want %v", i, got[i], w)
		}
	}
	snap, wantSnap := r.Snapshot(), want.Snapshot()
	for _, b := range bs[20_000:20_100] {
		if g, w := r.Update(b), want.Update(b); !same(g, w) {
			t.Fatalf("Update = %v, want %v", g, w)
		}
		if g, w := r.Close(b), want.Close(b); !same(g, w) {
			t.Fatalf("Close = %v, want %v", g, w)
		}
	}
	if err := r.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if err := want.Restore(wantSnap); err != nil {
		t.Fatal(err)
	}
	for _, b := range bs[20_000:] {
		if g, w := r.Close(b), want.Close(b); !same(g, w) {
			t.Fatalf("after Restore, Close = %v, want %v", g, w)
		}
	}
	if r.Failed() != nil {
		t.Errorf("Failed = %v", r.Failed())
	}
}

func TestCompileReportsTheErrorsPlace(t *testing.T) {
	p := newPool(t, "watch")
	_, err := p.Compile(t.Context(), id.New(time.Now()), "indicator(title = \"t\")\nplot(\"v\")\nx = \n")
	var e *scriptrt.Error
	if !strings.Contains(err.Error(), "3:") || !errorsAs(err, &e) || e.Line != 3 {
		t.Errorf("Compile = %v, want an error on line 3", err)
	}
	d, err := p.Compile(t.Context(), id.New(time.Now()), source(t, "bbands"))
	if err != nil || d.Title != "Bollinger Bands" || len(d.Plots) != 3 || d.Params[1].Default != 2.0 {
		t.Errorf("Compile = %+v, %v", d, err)
	}
}

func errorsAs(err error, e **scriptrt.Error) bool {
	x, ok := err.(*scriptrt.Error) //nolint:errorlint // the pool returns it unwrapped
	*e = x
	return ok
}

// The size checks refuse the single step of the spike that allocated
// 1.5 GiB, on every operating system, and the watch cancels a script that
// builds many values each within them.
func TestAWorkerStopsScriptsThatBuildTooMuch(t *testing.T) {
	p := newPool(t, "watch")
	owner := id.New(time.Now())
	for _, c := range []struct{ body, reason string }{
		{"    x = [0.0] * 100000000", "cannot build"},
		{hog, "used more than 128 MiB"},
	} {
		log := &disabledLog{}
		r := newRemote(t, p, owner, adversarial(c.body), log)
		out := r.CloseAll(bars(10))
		if !strings.Contains(log.last(), c.reason) || !math.IsNaN(out[9][0]) || r.Failed() != nil {
			t.Errorf("%s: disabled for %q, outputs %v, failed %v; want %q", c.body, log.last(), out[9], r.Failed(), c.reason)
		}
	}
	// The worker still serves its owner.
	if out := newRemote(t, p, owner, source(t, "sma"), &disabledLog{}).CloseAll(bars(20)); math.IsNaN(out[19][0]) {
		t.Error("the worker stopped serving after the scripts it stopped")
	}
}

// Killing a worker mid-history fails its instances, which report it so
// their series start over, leaves other owners' workers running, and the
// owner's next instance starts a new worker.
func TestAKilledWorkerFailsOnlyItsOwnersInstances(t *testing.T) {
	p := newPool(t, "watch")
	ann, bob := id.New(time.Now()), id.New(time.Now())
	src := source(t, "bbands")
	a, b := newRemote(t, p, ann, src, &disabledLog{}), newRemote(t, p, bob, src, &disabledLog{})
	if err := a.w.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	out := a.CloseAll(bars(50))
	if a.Failed() == nil || !math.IsNaN(out[49][0]) {
		t.Fatalf("the killed worker's instance: Failed = %v, output %v", a.Failed(), out[49])
	}
	if out := b.CloseAll(bars(50)); b.Failed() != nil || math.IsNaN(out[49][0]) {
		t.Errorf("another owner's instance: Failed = %v, output %v", b.Failed(), out[49])
	}
	again := newRemote(t, p, ann, src, &disabledLog{})
	if again.w == a.w {
		t.Fatal("the owner's next instance used the dead worker")
	}
	if out := again.CloseAll(bars(50)); math.IsNaN(out[49][0]) {
		t.Error("the owner's new worker computed nothing")
	}
}
