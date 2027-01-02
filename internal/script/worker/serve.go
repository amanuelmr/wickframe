// SPDX-License-Identifier: AGPL-3.0-only

// Package worker runs user scripts in a worker process (ADR-0018), so a
// script that exhausts memory ends only its worker. Serve is the worker's
// side; Pool starts workers, one per owner, and gives the host indicators
// that compute in them.
package worker

import (
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync/atomic"
	"time"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	scriptrt "github.com/amanuelmr/wickframe/internal/script/runtime"
)

// Command is the subcommand of the wickframe binaries that runs a worker.
const Command = "script-worker"

type op uint8

const (
	opCompile op = iota + 1
	opNew
	opUpdate
	opClose
	opSnapshot
	opRestore
	opDrop
)

type request struct {
	Op       op
	Source   string // opCompile, opNew
	Params   indicator.Params
	Limits   scriptrt.Limits
	Instance uint32
	Bars     []marketdata.Candle
	Snapshot uint64
	Dropped  []uint64 // snapshots the host no longer holds
}

type response struct {
	Err         *scriptrt.Error // opCompile and opNew failed
	Declaration scriptrt.Declaration
	Instance    uint32
	Outputs     []indicator.Output
	Disabled    string // why the instance stopped, if it has
	Snapshot    uint64
}

func init() {
	gob.Register(indicator.Source(""))
}

// exitOverLimit is the exit status of a worker whose heap passed its limit.
const exitOverLimit = 3

// Main runs a worker on stdin and stdout, with memoryMiB of heap: past half
// of it, the running script is cancelled, and past all of it, the worker
// exits. It also sets the operating system's limit where there is one.
func Main(memoryMiB int) { run(uint64(memoryMiB)<<20, true) } //nolint:gosec // config validates it is positive

// run is Main, without the watch for tests of the operating system's limit.
func run(limit uint64, watch bool) {
	if err := limitMemory(limit); err != nil {
		fmt.Fprintln(os.Stderr, "script worker: set the memory limit:", err)
	}
	debug.SetMemoryLimit(int64(limit / 2)) //nolint:gosec // a few GiB at most
	s := newServer()
	if watch {
		go s.watch(limit)
	}
	if err := s.serve(os.Stdin, os.Stdout); !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, "script worker:", err)
		os.Exit(1)
	}
}

type server struct {
	instances map[uint32]*scriptrt.Instance
	snapshots map[uint64]indicator.State
	next      uint64
	running   atomic.Pointer[scriptrt.Instance]
}

func newServer() *server {
	return &server{instances: map[uint32]*scriptrt.Instance{}, snapshots: map[uint64]indicator.State{}}
}

func (s *server) serve(r io.Reader, w io.Writer) error {
	dec, enc := gob.NewDecoder(r), gob.NewEncoder(w)
	for {
		var req request
		if err := dec.Decode(&req); err != nil {
			return err //nolint:wrapcheck // io.EOF when the host closes
		}
		if err := enc.Encode(s.handle(req)); err != nil {
			return fmt.Errorf("send a response: %w", err)
		}
	}
}

func (s *server) handle(req request) response {
	for _, d := range req.Dropped {
		delete(s.snapshots, d)
	}
	var resp response
	switch req.Op {
	case opCompile:
		sc, err := scriptrt.Compile(req.Source)
		if err != nil {
			resp.Err = asError(err)
			return resp
		}
		resp.Declaration = sc.Declaration
	case opNew:
		sc, err := scriptrt.Compile(req.Source)
		var in *scriptrt.Instance
		if err == nil {
			in, err = sc.New(req.Params, req.Limits)
		}
		if err != nil {
			resp.Err = asError(err)
			return resp
		}
		s.next++
		resp.Instance = uint32(s.next) //nolint:gosec // wraps only after 4 billion instances in one worker
		s.instances[resp.Instance] = in
	case opDrop:
		delete(s.instances, req.Instance)
	case opUpdate, opClose, opSnapshot, opRestore:
		return s.run(req)
	}
	return resp
}

// run runs a request on an instance, which the watch may cancel meanwhile.
func (s *server) run(req request) response {
	var resp response
	in := s.instances[req.Instance]
	if in == nil {
		resp.Disabled = "the script's worker lost it"
		return resp
	}
	s.running.Store(in)
	defer s.running.Store(nil)
	if req.Op == opUpdate {
		resp.Outputs = []indicator.Output{in.Update(req.Bars[0])}
	} else if req.Op == opClose {
		resp.Outputs = in.CloseAll(req.Bars)
	} else if req.Op == opSnapshot {
		s.next++
		resp.Snapshot = s.next
		s.snapshots[s.next] = in.Snapshot()
	} else if st, ok := s.snapshots[req.Snapshot]; !ok {
		resp.Disabled = "the script's worker lost a snapshot"
		return resp
	} else if err := in.Restore(st); err != nil {
		resp.Disabled = err.Error()
	}
	if err := in.Err(); err != nil {
		resp.Disabled = err.Error()
	}
	return resp
}

func asError(err error) *scriptrt.Error {
	var e *scriptrt.Error
	if errors.As(err, &e) {
		return e
	}
	return &scriptrt.Error{Msg: err.Error()}
}

// watch cancels the running script when the heap grows past half of limit,
// and exits when it grows past limit, which a single step can only do by
// building many values within the size checks.
func (s *server) watch(limit uint64) {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	for range time.Tick(time.Millisecond) {
		metrics.Read(sample)
		heap := sample[0].Value.Uint64()
		if heap > limit {
			fmt.Fprintf(os.Stderr, "script worker: the heap holds %d MiB, over the limit of %d MiB\n", heap>>20, limit>>20)
			os.Exit(exitOverLimit)
		}
		if heap > limit/2 {
			if in := s.running.Load(); in != nil {
				in.Cancel(fmt.Sprintf("used more than %d MiB of memory", limit>>21))
				runtime.GC()
			}
		}
	}
}
