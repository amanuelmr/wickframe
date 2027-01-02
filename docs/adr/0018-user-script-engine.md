---
status: accepted
date: 2027-01-01
decision-makers: "@amanuelmr"
---

# ADR-0018: Starlark as the user-script engine for custom indicators, run in a worker process

## Context and Problem Statement

Custom indicators (FR-IND-06, M4) need a scripting language that runs user code
per bar over up to 100,000 bars inside the server, under the constraints in
[ADR-0011](0011-scripting-engine.md) and NFR-SEC-05: no I/O, a step or time budget,
a memory budget, and deterministic output. ADR-0011 deferred the choice between
Starlark and goja to a spike. This ADR records the desk research, the spike's
measurements and the choice.

## Decision Drivers

* Sandbox strength and crash safety (a script must never take down the process).
* Deterministic, reproducible CPU limits.
* Performance over long histories.
* Familiarity for traders (Pine Script is the reference point).
* Editor experience in the browser (Monaco).
* Maintenance health.

## Considered Options

| Engine | Status (verified 2026-11-14) | Execution limit | Memory limit | Notes |
|---|---|---|---|---|
| `go.starlark.net` | Untagged; commit 2026-10-21; BSD-3; Google-maintained | `SetMaxExecutionSteps` (deterministic) and `Cancel` (wall clock) | None. The README recommends a separate process for hard limits | Python-like. No clock, no randomness, ordered dicts: deterministic by design. No known advisories. |
| `dop251/goja` | Untagged; commit 2026-11-10; MIT; one main maintainer (Grafana keeps the `sobek` fork) | `Interrupt` from a timer (not deterministic), call-stack limit | None | JavaScript, with TypeScript completions in Monaco through a `.d.ts`. Open issue #848 (2026-11-03): fuzzing found inputs that crash the host, including stack overflows that `recover()` cannot catch. |
| `risor` | v2.2.0; v3 in alpha; Apache-2.0 | Exact step limit | Exact allocation limit | The only engine with built-in memory limits, but too young to depend on. Watch. |
| `wazero` + guest language | v1.12.0; Apache-2.0 | Context cancellation | Hard page limit | Strongest isolation, but needs a guest language and toolchain. Fallback for multi-tenant hosting. |
| `expr` | v1.17.8 | Always terminates | — | No per-bar state; stays for alert conditions only (ADR-0011). |
| `yaegi` | v0.16.3 | — | — | Rejected: exposes the Go standard library and `unsafe`, cannot be sandboxed. |

## Decision Outcome

Chosen option: **Starlark, with scripts always running in a worker process.**
The spike confirmed the proposal on four of the five criteria: Starlark is faster
on three of the four scripts, its step counts are exact and stable, it refuses
recursion, and nothing crashed it. goja still has two open inputs that kill the
process. The spike also found that **neither engine can bound memory in process**:
one Starlark list repeat or one goja typed array allocates 1.5 GiB in a single
step, before any watchdog can react. ADR-0011 put scripts in a separate process
only on multi-tenant servers. Because scripts can be imported from files
(FR-IND-07), a personal install runs other people's code too, so the worker
process applies in every mode.

### Spike results

Run on 2027-01-01 on an Apple M4 (10 cores, 24 GB, macOS 27.0) with Go 1.27.4,
`go.starlark.net v0.0.0-20261221180255-43101ead1d42` and
`github.com/dop251/goja v0.0.0-20261231123138-920737dd7ef2`. Reproduce with
`cd spikes/script-engine && go run .`.
The same four scripts, written idiomatically in each language, give identical
plots in both engines over 100,000 bars of a seeded random walk.

**1. Time and allocations per bar** (the script reads series from Go and returns
a tuple or array of plots; compile and init take 7–25 µs in both):

| Script | Starlark ns/bar | goja ns/bar | Starlark allocs/bar | goja allocs/bar | Starlark B/bar | goja B/bar |
|---|---|---|---|---|---|---|
| SMA(20), rolling sum | 391 | 468 | 10.0 | 14.7 | 208 | 581 |
| EMA(20) | 273 | 380 | 8.0 | 11.8 | 232 | 559 |
| RSI(14), Wilder | 1,246 | 777 | 43.5 | 21.3 | 956 | 731 |
| Bollinger(20, 2), three plots, two loops over the window | 3,391 | 6,333 | 180.0 | 233.8 | 1,832 | 2,430 |

A 100,000-bar history costs 27–340 ms per script. goja wins only on RSI, the
script that reads and writes its state dict most, where Starlark allocates twice
as often.

**2. Steps per bar.** After warm-up, every Starlark script takes the same number
of steps on every bar: SMA 40, EMA 20, RSI 30, Bollinger 450. The only variation
is branches during warm-up (EMA's seeding bar takes 30). A fixed per-bar budget is
therefore exact and reproducible. goja has no step counter, only a wall-clock
interrupt.

**3. Adversarial scripts.** The caps tested were a Starlark step budget of 10,000
per bar, and a watchdog sampling the heap every 1 ms. The watchdog cancels a
call after 100 ms or at 64 MiB of heap growth, and exits the process at 1 GiB,
standing in for an OS limit. Each script ran in its own child process.

| Script | Starlark | goja |
|---|---|---|
| Unbounded append loop | Step budget, at once, no growth | Time budget after 100 ms, 36–46 MiB |
| 1 MB string appended to state every bar | Heap cap at bar 67–78, 64–74 MiB | Heap cap at bar 67, 64 MiB |
| String doubling | Heap cap, 112 MiB (one step doubles past it) | goja's own string-length `RangeError` |
| One 1.5 GiB allocation (`[0.0] * 100000000`, `new Float64Array(2e8)`) | 1.5 GiB in one step; only the process exit stopped it | 1.5 GiB allocated and returned before the watchdog looked |
| Unbounded recursion | Refused: Starlark forbids recursion | Call-stack limit exception |

The worst case is the largest single operation, not the caps. Starlark's repeat
check allows up to 2^30 elements, which is 16 GiB for a list. Only a limit
outside the Go heap bounds that.

**4. goja's crash inputs** (issue #848, run in child processes with
`SetMaxCallStackSize(1000)` and a `recover`). Inputs 1–9 no longer crash on the
2026-12-31 master: three throw a JS exception and six run. Inputs 12a (a Proxy
whose target's prototype is the Proxy) and 12b (an Error whose name is itself)
**kill the process** with a Go stack overflow, which `recover` cannot catch. The
fix, goja PR #966, was still open on 2027-01-01. Inputs 10, 11 and 13 have no
public reproducer.

**5. Editor effort.** Measured in a scratch Vite build with `monaco-editor`
0.58.0. The editor core is 689 KB gzip plus a 96 KB worker for either engine.
goja's completions, hover and type errors come from Monaco's TypeScript service
and a `.d.ts` of about 60 lines, about half a day. The service adds 301 KB gzip
plus a 1,454 KB worker. Starlark uses Monaco's Python tokenizer (1 KB) and needs
its own completion and signature provider, fed from the same builtin list that
the worker registers. Its errors come from the server's compile step. That is
about two to three days (an estimate). It is a one-off cost and small next to the
sandbox difference.

### Consequences

* Good, because step budgets are exact, so a script that fits today fits on every
  machine, and Starlark's determinism suits the indicator reference tests.
* Good, because no known input crashes the engine, and the worker process means a
  future one would only end the worker.
* Good, because the Starlark editor bundle skips the 1.7 MB TypeScript service.
* Bad, because every script call crosses a process boundary. History is sent in
  batches, so this costs one round trip per live bar per worker, not per script
  per bar.
* Bad, because Starlark is slower than goja on dict-heavy state (RSI 1.6×), and
  completions need a hand-written provider.
* Bad, because the memory bound depends on the OS: an address-space limit on
  Linux, a job object on Windows, and on macOS only the worker's own watchdog.

### Confirmation

* The spike module stays in the repo, and its results are recorded above.
* Job 2 carries the adversarial suite below as tests, and runs fuzz tests on
  compile and step in CI.
* Revisit if Starlark's per-bar cost blocks a real script under NFR-PERF budgets,
  or if goja fixes #848 and becomes the better fit. wazero remains the fallback
  if the worker's OS limits prove insufficient.

## Implementation outline (job 2)

Job 2 starts only when the owner says so.

**Packages.**

| Path | Role |
|---|---|
| `internal/script` | Domain: `Script` (owner, name, source, version, disabled reason), `Service` with owner checks, `Repository` port. Owns the `scripts` table. |
| `internal/script/runtime` | The Starlark sandbox. Compiles a script, reads its declarations and runs `step`. Implements `indicator.Indicator`, with `Update` running on a copy of the state. Used directly only by tests and by the worker. |
| `internal/script/worker` | The worker process (`wickframe script-worker`, the same binary) and the host side: a pool, one worker per owner, speaking `encoding/gob` over the worker's stdin and stdout (see the amendment below). |
| `internal/api/httpapi` | `/scripts` operations. Scripts join the indicator catalogue as `script:<id>` for their owner. |
| `migrations/{sqlite,postgres}` | The `scripts` table, same number in both. |
| `web/src/features/scripts` | Editor route, loaded lazily (the editor alone is over the chart-route budget). |

**What scripts see.** A script is one file that declares itself at top level, then
defines `init()` and `step(s)`:

```python
indicator(title = "Bollinger Bands", pane = "overlay")
length = param("length", 20, min = 2, max = 500)
plot("basis")
plot("upper")
plot("lower")

def init():
    return {}

def step(s):
    if len(close) < length:
        return (nan, nan, nan)
    ...
```

* `open`, `high`, `low`, `close`, `volume`: read-only series. `x[0]` is the
  current bar, `x[k]` is k bars back, and `len(x)` is the number of bars so far.
  Indexing before the first bar is an error, as in Python. Series stay in Go.
* `param` and `plot` calls become the descriptor's params (JSON Schema with
  bounds) and outputs, at most `indicator.MaxOutputs`. `step` returns one value
  per plot, with `nan` for none.
* `init()` returns the state. It may hold only None, bools, numbers, strings,
  lists, dicts and tuples, so the host can deep-copy it for `Snapshot`, `Restore`
  and `Update`.
* `ta.<id>(source, params...)`, declared at top level, returns a series computed
  by the built-in Go engine. Scripts build on built-in indicators instead of
  re-looping the window.
* Predeclared: `nan`, `isnan`, `math`. There is no `load`, clock, randomness or
  I/O.
* `indicator(lookback = n)`, 2,000 by default and at most 5,000, is how many bars
  back the series can be read. A chart computes a script from that many bars
  before the first one it shows, so its values there do not depend on where the
  computation started.

**Limits** (config keys with these defaults, exceeding one disables the script
with the reason shown in the editor and on the chart):

* Source at most 64 KiB.
* One operation builds at most 1,048,576 list elements or 16 MiB of string: `+`,
  `*` and their augmented forms, and `list`, `dict`, `sorted` and the other
  builtins that copy, are checked before they allocate. This bounds the single
  step that allocated 1.5 GiB in the spike on every OS, macOS included, whose
  only other bound is the watchdog. An operand that can only be a float skips
  the check, so numeric loops run at full speed.
* Step budget per bar 100,000, about 0.75 ms at the spike's 7.5 ns per step,
  over 200× the Bollinger script. The budget per history run is 2×10^9.
* State at most 10,000 elements after each `Close`, counted as it is copied. This
  bounds the "grow every bar" attack deterministically.
* Worker heap: the watchdog cancels the running call at 256 MiB of growth.
  The OS limit ends the worker at 512 MiB: `RLIMIT_AS` set by the worker at
  start on Linux, a job object on Windows, and the watchdog's own exit on macOS.
  A script that was running when its worker died twice is disabled.

**Worker process.** The host sends `Compile`, then `Close` with batches of up to
10,000 bars to compute a whole range, then `Update` and `Close` for live bars.
When a worker dies, its scripts' series are computed again from their stored
source and the bars, with the indicator cache's backoff, in a new worker
started on first use. Scripts run in their own goroutine pool on the
host side, never in the alert engine's loop (ADR-0011).

**Import and export (FR-IND-07).** The file is the script source (`.star`),
which is self-describing through its `indicator`, `param` and `plot` calls.
Export downloads it (`GET /scripts/{id}/source`). Import uploads it
(`POST /scripts` with the file). The worker compiles and validates it, and the UI
shows the declared params and plots and that it is code, before saving it as a
new script owned by the importer. Nothing is fetched from a URL.

**Tests.**

* Reference: the spike's SMA, EMA, RSI and Bollinger scripts match the built-in
  indicators within the FR-IND-02 tolerance.
* Path equivalence: `indicatortest` runs against the script adapter, so replay,
  live updates and snapshot restore are bit-identical.
* Adversarial, each asserting the script is disabled with its reason and the main
  process keeps serving: the spike's five scripts, a state that grows past its
  cap, `[0.0] * (2**30 - 1)`, deeply nested lists, a history run past its budget,
  source over 64 KiB, and a script that never returns.
* Worker: killing a worker mid-history marks its series errored, and the others
  continue; restart uses backoff.
* Fuzz: `FuzzCompile` on source text, `FuzzStep` on candles for a fixed script,
  both in CI.
* API and e2e: create, edit with `If-Match`, export and import round trip; the
  chart shows a script's plots.
* Benchmarks: `BenchmarkScript/<name>` in the nightly benchstat job.

## Amendment (2027-01-02, job 2)

* **Protocol.** The worker speaks `encoding/gob` over its stdin and stdout
  instead of `hashicorp/go-plugin` over gRPC. Neither go-plugin, gRPC nor protoc
  is in the repository, and the worker is our own binary, so a versioned wire
  contract for third parties (ADR-0016's reason for gRPC) does not apply: host
  and worker always come from the same build. Snapshots stay in the worker and
  the host holds their IDs, dropped when the host no longer references them.
* **Restart.** A series whose worker died is computed again from history rather
  than restored from a snapshot, since the worker held the snapshots.
* **Pane.** The pane values are the descriptor's, `overlay` and `separate`.

## More Information

* Starlark in Go: <https://github.com/google/starlark-go> (README section
  "Bounding time, memory, and other resources")
* goja: <https://github.com/dop251/goja> (issue #848, PR #966, both checked
  2027-01-01); sobek: <https://github.com/grafana/sobek>
* risor: <https://github.com/risor-io/risor>
* wazero: <https://github.com/tetratelabs/wazero>
* Related: [ADR-0011](0011-scripting-engine.md), [ADR-0016](0016-connector-extension-model.md),
  [ADR-0021](0021-backtesting.md) (reuses this engine).
* Desk research verified 2026-11-14; spike run 2027-01-01.
