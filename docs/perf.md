# Performance budgets

How the M1 performance budgets (requirements §3, NFR-PERF-01/02/03/07, NFR-UX-01)
are measured, and the numbers measured. Rerun them all with `make perf`, which
builds the binary first.

The exit criterion asks for the budgets on the reference hardware of
requirements §3: a server with 2 vCPU and 4 GB on Linux, and a mid-range 2022
laptop with current Chrome as the client. Each budget is therefore measured on
a stand-in for that hardware as well as on a fast machine:

- **Server side** (NFR-PERF-07, NFR-PERF-03): the CI `perf` job runs the Go
  checks in a `golang` container limited with `--cpus=2 --memory=4g` on the
  linux/amd64 runner, and asserts the budgets themselves there.
- **Client side** (NFR-PERF-01, NFR-PERF-02): Chrome's CPU throttle at 4×
  (`Emulation.setCPUThrottlingRate`) on the development machine stands in for
  the laptop, and the budgets are asserted on that run. It is an approximation:
  it slows the main thread only, not the GPU, the network or the disk.

CI's `e2e` job runs the browser checks unthrottled on shared, GPU-less runners
and asserts the budgets themselves, as it measured within them.

## Numbers

Development machine: Apple M4 (10 cores), 24 GB, macOS 27.0, Google Chrome
159.0.8154.113, headless. CI: GitHub's ubuntu-latest runner, Playwright's
Chromium; the reference stand-in is the `perf` job's container on that runner.
Measured on 2026-12-24 at commit 7a1a1f2; the CI and reference stand-in ranges
span CI runs 51606189170 and 51607652927. NFR-PERF-02 was measured again at
commit 2819d6f, after the fix below, with CI runs 51618651093 and 51619177425.

| Budget | Measure | M4 | Reference stand-in | CI (ubuntu-latest) | Asserted |
|---|---|---|---|---|---|
| NFR-PERF-07: 5,000 bars ≤ 50 ms p95 | History path, SQLite | p95 5.0 ms | p95 19.0–22.9 ms (2 vCPU, 4 GB) | — | 50 ms, not under `-race` |
| | History path, PostgreSQL 16 / 18 | — | — | p95 6.0 / 4.4 ms | 50 ms |
| NFR-PERF-03: ≤ 100 ms p95 added | Hub to WebSocket frame read | p95 38 µs | p95 43 µs (2 vCPU, 4 GB) | — | 100 ms |
| | Candle frame to drawn, in the browser | p50 6–15 ms | — | p50 13–15 ms | reported only |
| NFR-PERF-05: ≤ 1 s p95 for 10,000 alerts | Closed bar published to evaluation stored, SQLite | — | p95 253–389 ms, p50 134–186 ms (2 vCPU, 4 GB) | — | 1 s |
| NFR-PERF-01: first candle paint ≤ 1.0 s p95 | 5,000 stored bars, 3 indicators, 10 loads | p95 213 ms | p95 707 ms (4× throttle) | p95 241–346 ms | 1.0 s |
| NFR-PERF-02: ≥ 55 fps | 20,000 bars, 5 indicators, pan and zoom | 60.0 fps | 59.4–60.0 fps, p95 frame 16.7–16.8 ms (4× throttle) | 57.6–60.0 fps | 55 fps |
| QS5 / NFR-PERF-04: ≤ 100 ms p95 added, 200 clients, 500 instruments | Hub to frame read through the gateway, 180 healthy clients, 20 throttled | p95 40 ms, p50 14 ms, p99 73 ms | — | p95 30 ms, p50 18 ms, p99 43 ms | 100 ms; the 20 throttled closed with 1013 |
| NFR-PERF-06: ≤ 1 GB RSS at the NFR-PERF-04 load | Server with a 500-instrument fake source, 200 clients | 242 MB after 40 s | peak 231 MiB over 10 min (2 CPUs, 4 GB) | — | 1 GB peak (VmHWM) |
| NFR-UX-01: live chart ≤ 5 min | Process start to first candle paint, fake source | 1.3 s | — | 1.3 s | 5 s |

NFR-PERF-02 missed its budget on the 4× throttled run at first, at 45–51 fps
with a p95 frame of 33–50 ms. A CPU profile showed why: the live updates, once
a second, each rebuilt all 20,000 points of every series, as Lightweight Charts
5.3 does on any update to a series, in about 350 ms. Each series is now drawn as
its newest 100 bars and the rest (10-frontend §7), and the throttled run holds
59–60 fps. One rebuild of every series remains when a bar opens, as the library
re-sends every series when a time point is added: about 300–400 ms at 4×, once
per bar.

The NFR-PERF-02 test also draws eight drawings, one of each of the trend line,
rectangle, Fibonacci retracement, parallel channel, Fibonacci extension, position,
price range and date range, each across all the bars loaded so all stay on screen.
With them the M4 holds 60.0 fps and 59.0 fps at 4×, p95 frame 16.7–16.8 ms. A pane
in percent scale is drawn whole, not split, as Lightweight Charts takes each series'
percentage from its own first bar shown; there each live update rebuilds the pane's
series again. Run once with the price pane in percent (the same test, switched to
percent before it measures), the M4 held 60.0 fps and 59.1 fps at 4×, p95 frame
16.8 ms; the test asserts linear only.

In a 2x2 grid (FR-CHART-09) the same test pans and zooms the first chart while the
other three, copies of it with the same indicators, stream alongside. Measured on the
M4 at commit 1c84293 on 2026-12-28, it held 60.0 fps and 59.4 fps at 4×, p95 frame
16.7–16.8 ms, and CI runs it unthrottled as it does the single chart.

The QS5 numbers above come from the nightly workflow's two load tests
(`.github/workflows/nightly.yml`), measured on the M4 at commit 8a2a60b and
in nightly run 52075515869 at a8ba617. The
gateway test publishes ten updates a second and a closed bar every second for
each of 500 instruments for a minute; 180 clients hold 25 subscriptions each,
and 20 hold 200 and read one frame a second. Their writes stall, time out after
10 s and close them as fallen behind. Frames carry no server time, so the
running-server test measures memory only, and latency is the gateway test's.

## Method

**NFR-PERF-07** (`internal/store/storetest/history.go`, run by the SQLite and
PostgreSQL contract tests). It stores 5,001 closed 1m bars with their coverage,
and reads them 50 times through `History.Candles` as `GET /candles` does (limit
5,000, plus one to tell whether there are older bars), with a source that fails
the test if it is asked. It reports p50 and p95. Under the race detector, as
`make check` and CI's `go` and `postgres` jobs run it, the timing is meaningless,
so it only reports; the `perf` job and a second `postgres` step run it without.
The reference stand-in runs SQLite only, as the PostgreSQL tests start their
database in a container of their own.
`BenchmarkHistoryReads` in `internal/store/sqlite` measures the same read.

**NFR-PERF-05** (`internal/app/alerts_perf_test.go`), measured on the alert
engine's branch at commits 68d0872 and 5d5d9e4. It runs 10,000 alerts on 20
series through the real engine on SQLite, and times 30 rounds of every series
closing a bar at once, from the bar's publish to its evaluation stored. Each
closed bar stores every alert's state, the worst case.

**NFR-PERF-03** (`internal/api/ws/latency_test.go`). It times 200 forming
updates from their publish on the hub to a WebSocket client reading the frame on
loopback, through the real gateway. An update from a source reaches the hub
through synchronous calls in the source's stream goroutine (validation and the
publisher), so the hub is where the server's added time starts. In the browser,
`onboarding.spec.ts` reports the time from a candle frame reaching the page to
the chart drawing it.

**NFR-PERF-01** (`web/e2e/perf.spec.ts`). The test program
`internal/e2e/seedbars` stores 5,000 closed 1m bars of `fake:DEMO` through the
store, as if a source had loaded them. The test adds SMA, EMA and RSI to the
default layout through the indicator picker, then opens it 10 times, each in a
new page, and reads the `wickframe:first-paint` performance mark, which the
chart engine sets in the animation frame that draws its first bars. The chart's
first page is 2,000 bars; the other 3,000 stay stored for scrolling back.

**NFR-PERF-02** (`web/e2e/perf.spec.ts`). With 21,000 bars stored and SMA, EMA,
Bollinger Bands, RSI and MACD in the layout, the test zooms out and drags back
until the chart holds its maximum of 20,000 bars (19,999 closed and the forming
one) and no request is in flight. It then drags and zooms with the mouse for
5 seconds while recording every `requestAnimationFrame` time, and reports the
frame rate and the p95 frame time.

**NFR-UX-01** (`web/e2e/onboarding.spec.ts`). It starts the binary with no
configuration file on a fresh data directory, opens `/`, and measures from the
process start to the first-paint mark. It also checks the watchlist, the footer
status and a live update. It uses the offline fake source, as no test reaches an
exchange; the real default, Binance with no flags, was checked live on a fresh
data directory for PR #41 and again for PR #42 (first watchlist
`binance:BTCUSDT`, `binance:ETHUSDT`, first layout on `binance:BTCUSDT` 1m,
first paint 1.9 s after opening the page).

Every end-to-end test runs the built binary on a fresh data directory, and fails
if the page requests any host but the server, over HTTP or WebSocket.

## Rerunning

```sh
make perf                                  # build, the Go checks, then the browser checks
cd web && pnpm exec playwright test perf   # the browser checks against bin/wickframe
```

Locally the browser checks use the installed Google Chrome; set `PW_CHANNEL` to
use another channel. With `CI` set they run unthrottled only.
