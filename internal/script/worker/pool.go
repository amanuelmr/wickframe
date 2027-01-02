// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"bufio"
	"context"
	"encoding/gob"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	scriptrt "github.com/amanuelmr/wickframe/internal/script/runtime"
)

const (
	// callTimeout ends a worker that does not answer: a history run within
	// its step budget takes well under it.
	callTimeout = 2 * time.Minute
	// batch is the most bars sent in one request.
	batch = 10_000
	// deathsToDisable is how many times a worker may die while running a
	// script before the script is disabled.
	deathsToDisable = 2
)

// Pool runs scripts in workers, one per owner, started when first needed
// and again after one dies.
type Pool struct {
	command func() *exec.Cmd
	limits  scriptrt.Limits
	log     *slog.Logger

	mu     sync.Mutex
	procs  map[id.ID]*proc
	deaths map[string]int
}

// NewPool returns a Pool whose workers run command, a process that calls
// Main, and whose instances have limits.
func NewPool(command func() *exec.Cmd, limits scriptrt.Limits, log *slog.Logger) *Pool {
	return &Pool{command: command, limits: limits, log: log, procs: map[id.ID]*proc{}, deaths: map[string]int{}}
}

// Compile compiles src in owner's worker, returning its declaration or a
// *scriptrt.Error.
func (p *Pool) Compile(ctx context.Context, owner id.ID, src string) (scriptrt.Declaration, error) {
	w, err := p.proc(owner)
	if err != nil {
		return scriptrt.Declaration{}, err
	}
	resp, err := w.callContext(ctx, request{Op: opCompile, Source: src})
	if err != nil {
		p.died(owner, w, "")
		return scriptrt.Declaration{}, err
	}
	if resp.Err != nil {
		return scriptrt.Declaration{}, resp.Err
	}
	return resp.Declaration, nil
}

// New returns an instance of src with params in owner's worker. key names
// the script's version, whose instances are disabled once their worker has
// died deathsToDisable times while running them. disabled is called once,
// with the reason, when the instance is disabled.
func (p *Pool) New(owner id.ID, key, src string, params indicator.Params, disabled func(reason string)) (indicator.Indicator, error) {
	w, err := p.proc(owner)
	if err != nil {
		return nil, err
	}
	resp, err := w.call(request{Op: opNew, Source: src, Params: params, Limits: p.limits})
	if err != nil {
		p.died(owner, w, key)
		return nil, err
	}
	if resp.Err != nil {
		return nil, resp.Err
	}
	r := &Remote{p: p, owner: owner, w: w, inst: resp.Instance, key: key, disabled: disabled}
	runtime.AddCleanup(r, func(d dropped) { d.w.dropInstance(d.inst) }, dropped{w, resp.Instance})
	return r, nil
}

type dropped struct {
	w    *proc
	inst uint32
}

// Close stops the workers.
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for owner, w := range p.procs {
		w.stop()
		delete(p.procs, owner)
	}
}

func (p *Pool) proc(owner id.ID) (*proc, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w := p.procs[owner]; w != nil {
		return w, nil
	}
	w, err := start(p.command(), p.log)
	if err != nil {
		return nil, err
	}
	p.procs[owner] = w
	return w, nil
}

// died forgets a worker that stopped, and counts its death against the
// script key it was running, if any. It reports whether key is now disabled.
func (p *Pool) died(owner id.ID, w *proc, key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.procs[owner] == w {
		delete(p.procs, owner)
		p.log.Warn("a script worker stopped", "error", w.dead)
	}
	if key == "" {
		return false
	}
	p.deaths[key]++
	return p.deaths[key] >= deathsToDisable
}

// proc is a running worker. It answers one request at a time.
type proc struct {
	cmd    *exec.Cmd
	stdin  io.Closer
	enc    *gob.Encoder
	dec    *gob.Decoder
	exited chan struct{}

	mu   sync.Mutex
	dead error

	dmu     sync.Mutex
	dropped []uint64
}

func start(cmd *exec.Cmd, log *slog.Logger) (*proc, error) {
	cmd.Env = []string{} // a worker needs none of the server's settings or secrets
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("start a script worker: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start a script worker: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("start a script worker: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start a script worker: %w", err)
	}
	w := &proc{cmd: cmd, stdin: stdin, enc: gob.NewEncoder(stdin), dec: gob.NewDecoder(bufio.NewReader(stdout)), exited: make(chan struct{})}
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			log.Warn("script worker: " + sc.Text())
		}
		_ = cmd.Wait()
		close(w.exited)
	}()
	return w, nil
}

func (w *proc) call(req request) (response, error) {
	return w.callContext(context.Background(), req)
}

// callContext sends req and returns the answer. A worker that fails to
// answer in time, or at all, is ended and stays dead.
func (w *proc) callContext(ctx context.Context, req request) (response, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dead != nil {
		return response{}, w.dead
	}
	w.dmu.Lock()
	req.Dropped, w.dropped = w.dropped, nil
	w.dmu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = w.cmd.Process.Kill() })
	defer stop()
	var resp response
	err := w.enc.Encode(req)
	if err == nil {
		err = w.dec.Decode(&resp)
	}
	if err != nil {
		_ = w.cmd.Process.Kill()
		<-w.exited
		w.dead = fmt.Errorf("the script worker stopped (%v): %w", w.cmd.ProcessState, err)
		if ctx.Err() != nil {
			w.dead = fmt.Errorf("the script worker took longer than %s to answer: %w", callTimeout, ctx.Err())
		}
		return response{}, w.dead
	}
	return resp, nil
}

func (w *proc) dropSnapshot(s uint64) {
	w.dmu.Lock()
	w.dropped = append(w.dropped, s)
	w.dmu.Unlock()
}

func (w *proc) dropInstance(inst uint32) {
	go func() { _, _ = w.call(request{Op: opDrop, Instance: inst}) }()
}

func (w *proc) stop() {
	_ = w.stdin.Close()
	select {
	case <-w.exited:
	case <-time.After(time.Second):
		_ = w.cmd.Process.Kill()
	}
}

// Remote is a script instance running in a worker. It implements
// indicator.Indicator; once disabled, its outputs are NaN.
type Remote struct {
	p        *Pool
	owner    id.ID
	w        *proc
	inst     uint32
	key      string
	disabled func(string)
	stopped  string
	failed   error
}

var nanOutput = indicator.Output{math.NaN(), math.NaN(), math.NaN(), math.NaN(), math.NaN()}

// Failed returns why the worker running the instance stopped, after which
// the series it computes must be computed again by a new instance. It is nil
// once the instance is disabled.
func (r *Remote) Failed() error {
	if r.stopped != "" {
		return nil
	}
	return r.failed
}

func (r *Remote) do(req request) (response, bool) {
	if r.stopped != "" || r.failed != nil {
		return response{}, false
	}
	req.Instance = r.inst
	resp, err := r.w.call(req)
	if err != nil {
		r.failed = err
		if r.p.died(r.owner, r.w, r.key) {
			r.disable("its worker stopped twice while running it, most likely out of memory")
		}
		return response{}, false
	}
	if resp.Disabled != "" {
		r.disable(resp.Disabled)
	}
	return resp, true
}

func (r *Remote) disable(reason string) {
	if r.stopped == "" {
		r.stopped = reason
		r.disabled(reason)
	}
}

// WarmUp implements indicator.Indicator.
func (r *Remote) WarmUp() int { return 0 }

// Update implements indicator.Indicator.
func (r *Remote) Update(b marketdata.Candle) indicator.Output {
	resp, ok := r.do(request{Op: opUpdate, Bars: []marketdata.Candle{b}})
	if !ok || len(resp.Outputs) != 1 {
		return nanOutput
	}
	return resp.Outputs[0]
}

// Close implements indicator.Indicator.
func (r *Remote) Close(b marketdata.Candle) indicator.Output {
	return r.CloseAll([]marketdata.Candle{b})[0]
}

// CloseAll closes bars in order in as few requests as it can.
func (r *Remote) CloseAll(bars []marketdata.Candle) []indicator.Output {
	outs := make([]indicator.Output, 0, len(bars))
	for len(bars) > 0 {
		n := min(len(bars), batch)
		resp, ok := r.do(request{Op: opClose, Bars: bars[:n]})
		if !ok || len(resp.Outputs) != n {
			break
		}
		outs = append(outs, resp.Outputs...)
		bars = bars[n:]
	}
	for len(outs) < cap(outs) {
		outs = append(outs, nanOutput)
	}
	return outs
}

// state is a snapshot a worker holds for the host.
type state struct {
	w  *proc
	id uint64
}

// Snapshot implements indicator.Indicator.
func (r *Remote) Snapshot() indicator.State {
	resp, ok := r.do(request{Op: opSnapshot})
	s := &state{w: r.w, id: resp.Snapshot}
	if ok {
		runtime.AddCleanup(s, func(d state) { d.w.dropSnapshot(d.id) }, *s)
	}
	return s
}

// Restore implements indicator.Indicator. A snapshot of a worker that has
// since died restores nothing: the instance has failed and will be replaced.
func (r *Remote) Restore(st indicator.State) error {
	s, ok := st.(*state)
	if !ok {
		return indicator.ErrState
	}
	if s.w != r.w || s.id == 0 {
		if r.failed == nil && r.stopped == "" {
			return indicator.ErrState
		}
		return nil
	}
	r.do(request{Op: opRestore, Snapshot: s.id})
	return nil
}

var _ interface {
	indicator.Indicator
	CloseAll([]marketdata.Candle) []indicator.Output
	Failed() error
} = (*Remote)(nil)
