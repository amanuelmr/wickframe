# 06 · Indicator Engine

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-12-04 |
| **Requirements** | FR-IND-01…07, FR-CHART-04, NFR-PERF-01/05 |
| **Decisions** | [ADR-0010](../adr/0010-single-indicator-engine.md), [ADR-0011](../adr/0011-scripting-engine.md) |

## 1. Design goals

1. **One implementation** for history, live updates, charts and alerts.
2. **Bit-for-bit determinism**: identical inputs produce identical outputs on
   every platform (no map iteration order, no parallel float reductions).
3. **Verified correctness** against an independent reference.
4. **O(1) amortised work per update** for all built-ins (O(window) only where
   mathematically unavoidable, for example the max/min in Donchian Channels,
   which use monotonic deques). Bollinger Bands recompute their window's
   deviation in O(window) when a bar closes, because every O(1) method loses
   precision (see its formula page). Updating the forming bar stays O(1).

## 2. Model

### 2.1 Streaming state machine

```go
type Indicator interface {
    Update(b Candle) Output // revise the forming bar; idempotent for the same (t, rev)
    Close(b Candle) Output  // commit bar b; state advances
    WarmUp() int            // bars before outputs are valid
    Snapshot() State        // copy of the committed state
    Restore(s State) error  // replace the committed state with a snapshot
}
```

* `Update` computes from **committed state + the forming bar** without mutating
  committed state. Repeated `Update` calls for the same bar are therefore safe,
  and their cost does not accumulate.
* `Close` commits. History is computed by calling `Close` for each bar in order,
  which is the **same code path** as live data (ADR-0010). There is no separate
  vectorised batch implementation that could disagree.
* **Corrections** (`rev` > 0 on a closed bar): the cache restores the nearest
  snapshot at or before the corrected bar and replays from there (see §4).
* **Snapshots** are in-memory values, opaque outside the indicator. A snapshot
  owns its data: later `Close` calls do not change it, and `Restore` copies it,
  so one snapshot can be restored any number of times. `Restore` returns an
  error for a snapshot taken from another indicator type or other params. Its
  size is that of the indicator's state, for example one float per bar of an
  SMA's window.

### 2.2 Output

An `Output` is a fixed-size array of `float64` values (`MaxOutputs`, 5), one per
declared output (for example MACD has `macd`, `signal`, `histogram`). The slots
past the declared outputs are `NaN`. **Invalid values are `NaN`
internally** and are serialised as JSON `null`. They occur during warm-up and when
an output is undefined (for example VWAP before any volume has traded in its period).

### 2.3 Descriptor (registry metadata)

Every indicator registers a descriptor. The UI is generated from it, with no
per-indicator frontend code:

| Field | Example (RSI) |
|---|---|
| `id` | `rsi` |
| `name`, `shortName` | "Relative Strength Index", "RSI" |
| `category` | `momentum` (others: `moving_average`, `volatility`, `trend`, `volume`) |
| `params` | A list of params (kind, default, bounds), served as JSON Schema: `length` integer 2–500, default 14; `source` enum (close, open, high, low, hl2, hlc3, ohlc4), default close. A param is an integer, a number (such as Bollinger's multiplier, 0.1–10), a source, or a choice among named values (such as VWAP's anchor), and may carry help text that the settings form shows. |
| `outputs` | `[{id: "rsi", kind: "line"}]`. A kind is `line`, `dots` (Parabolic SAR), `histogram` (a column from zero in the colour of its sign, as MACD's) or `volume` (a column in the colour of its bar's direction). An output drawn away from its bar, as Ichimoku's spans are, has a `shift` of `sign × (param − 1)` bars, named by the param and the sign. |
| `pane` | `separate` (default) or `overlay` |
| `levels` | `[30, 70]` (default horizontal guides) |
| `range` | `[0, 100]` |
| `warmUp(params)` | `length` |
| `settle(params)` | `373` (`⌈ln(1e-12) / ln(1 − 1/length)⌉`) |
| `reference` | TA-Lib `RSI`; formula document link |
| `version` | `1`. Bumped if output semantics change. Saved layouts record the version. |

`warmUp` and `settle` are required of every indicator. `warmUp` is the number of
leading `null` values of the output that has the most; another output may start
sooner, as MACD's line does before its signal line. `settle` is how many bars after the warm-up the outputs
take to stop depending on the bar the computation started at: 0 for an
indicator over a finite window (SMA, Bollinger, Donchian), and for a recursive
one, the least `n` whose weight on the starting state, `(1 − α)^n`, is below
1e-12, with `α` its smoothing factor (`2 / (length + 1)` for EMA, `1 / length`
for Wilder smoothing in RSI, ATR and ADX). A composite adds the settle periods
of its chained parts (DEMA's two EMAs). Parts that run side by side (Keltner's
EMA and ATR) settle when the later of them does: the composite's settle period
is the largest of each part's warm-up plus settle period, less the composite's
warm-up. Any computation that starts `warmUp + settle` bars before
a range gives the range the same values as one from the first bar, within the
reference tolerance (§6), which a test checks for every built-in on every
dataset. Each formula page states the indicator's rule.

An **anchored** indicator (VWAP, anchored OBV) starts over at the open of each
anchor period, such as a session, and its descriptor gives the period that
holds a bar (`anchor(params)`). Its values depend on every bar of their period
and on none before it, so its settle period is 0 counted from the period's
first bar, and the cache computes a range from that bar (§4) instead of a
fixed number of bars before it. Parabolic SAR has no closed-form settle
period; its formula page states the measured bound.

## 3. Built-in indicator set (M1)

| Group | Indicators | Primary reference |
|---|---|---|
| Moving averages | SMA, EMA, WMA, VWMA, DEMA, TEMA, HMA | TA-Lib (SMA, EMA, WMA, VWMA, DEMA, TEMA, HMA, with HMA's √length rounding tested apart) |
| Volatility and bands | Bollinger Bands, ATR, Keltner Channels, Donchian Channels | TA-Lib (BBANDS, ATR, EMA and ATR for Keltner, DONCHIAN) |
| Momentum | RSI, MACD, Stochastic, Stochastic RSI, CCI, Williams %R, ROC, Momentum | TA-Lib |
| Trend | ADX / +DI / −DI, Parabolic SAR, Ichimoku Cloud, Supertrend | TA-Lib (ADX, SAR, SUPERTREND); formula fixtures (Ichimoku, checked against TA-Lib's where both have values) |
| Volume | Volume, OBV (anchored), MFI, VWAP (session-anchored), Accumulation/Distribution | TA-Lib (OBV, AD, SMA for Volume's average, VWAP per anchor period); formula fixtures (MFI, checked against TA-Lib's where it applies) |

This covers FR-IND-01's list plus common extras.

### 3.1 Conventions (documented because tools differ)

| Topic | Wickframe convention |
|---|---|
| EMA seeding | The first EMA value is the SMA of the first `length` values (matches TA-Lib). |
| Wilder smoothing (RSI, ATR, ADX) | Smoothing factor `1/length`, seeded with the simple average of the first `length` values (matches TA-Lib). |
| RSI with no price change | 50, the neutral value (matches TA-Lib since 0.8; earlier versions gave 0). |
| Window sums | Compensated (Neumaier) running sums, so a large value that leaves the window leaves no rounding error behind. TA-Lib's plain running sums can drift, so the tests call it per window. |
| Standard deviation (Bollinger) | **Population** standard deviation (matches TA-Lib and most charting platforms). |
| VWAP anchor | Session start (UTC midnight for 24x7 markets; regular-session open for equities). Other anchors (week, month) are configurable. On a daily or longer chart each bar is its own session. |
| OBV | Anchored like VWAP, by week by default, starting each period at 0: a total from the first bar of history would depend on where each range is computed from (§4). An unanchored total kept in the store is a follow-up. |
| MFI with no money flow | 50, the neutral value, as for RSI. TA-Lib gives 0 whenever a window's flow is under 1. |
| Displaced outputs (Ichimoku) | Computed at their bar; the chart draws the spans `displacement − 1` bars ahead and the lagging line as many behind, counting bars, so a gap does not change the distance. |
| Source price | `close` by default; `hl2`, `hlc3`, `ohlc4` are available. |
| Gaps | Indicators run over the bars that exist. They do not insert synthetic bars across gaps, and a period without trades is not a gap. After an unrecoverable gap (03 §2.6) each indicator starts over from a clean state, with no values during its warm-up, as at the start of history, so no value after the gap uses a bar before it. |

Each indicator's documentation page (generated from the descriptor plus a
Markdown formula file in `internal/indicator/docs/`) states the formula,
parameters, warm-up, outputs and reference (FR-IND-05).

## 4. Series cache and sharing

```text
SeriesKey = (instrument_id, tf, indicator_id, version, canonical_params)
```

* The **indicator cache** (`internal/indicator/cache`) holds one live instance
  per active `SeriesKey`, reference-counted by subscribers (chart sessions and
  alerts). Instances are fed by the lossless candle subscription. Forming bars
  only produce `Update` outputs and never change committed state.
* **Committed outputs** are kept in an in-memory ring per series together with
  their input bars: at least the last 5,000, and up to 1,000 more so that the
  ring always starts at a snapshot. A new series loads its newest bars
  cache-first, plus `warmUp + settle` bars before them. Ring bars within
  `warmUp + settle` bars of the first one loaded, or for an anchored indicator
  in the anchor period it is in unless the source keeps no older bar, are not
  served from the ring; REST computes them by replay instead.
* **Snapshots:** every 1,000 closed bars the cache stores an in-memory snapshot of
  the indicator state.
* **Corrections and backfills:** a closed bar older than the newest one (a `rev`
  correction, or bars recovered by gap backfill and read back from the store)
  is merged into the ring, and the cache restores the nearest snapshot at or
  before it and replays the ring from there. The replay runs over the ring's
  own bars, so it doesn't wait for the persister. A change older than the ring
  is ignored by the live series; REST replays it from the store.
  A gap closed as unrecoverable replays the ring from the first bar after it,
  where the indicator starts over (§3.1).
* **Older ranges** are computed by **replay** from stored candles: start at
  `from − (warmUp + settle)` bars, or for an anchored indicator at the open of
  the anchor period `from` is in, loaded through the cache-first history
  path, and discard the outputs before `from`. Where the source has no bars
  that early, the replay starts at its first bar: values that would need
  older bars are `null`, and those within `warmUp + settle` bars of the
  source's first bar depend on where its history begins, so they can differ
  from another installation's or from the same bars after more history is
  imported.
* Idle series (no subscribers for 10 min) are evicted.
  TODO: bound memory by a global cap (default 256 MB) with LRU eviction.
* Each committed or forming output is published as an `IndicatorEvent` on
  `indicator.<series_key>`, where `series_key` is
  `<instrument_id>.<tf>.<indicator_id>.v<version>.<canonical_params>` and the
  canonical params are the resolved params as a sorted, URL-encoded query
  string, for example `7.1m.rsi.v1.length=14&source=close`.

## 5. API surface

* `GET /api/v1/indicators`: the descriptor catalogue.
* `GET /api/v1/indicators/{id}/series?instrument&tf&from&to&limit&params`:
  values aligned to bar times; `null` during warm-up. `params` is one query
  parameter holding a JSON object, such as `params={"length":14}`, so values
  keep the types the descriptor's schema gives them; params left out take
  their defaults. An invalid param is a 422 naming it ([API](09-api.md)). A
  live series that holds every requested bar answers from its ring, so the
  values equal what subscribers were sent. A batch form returning several
  indicators in one request (for opening a layout) is planned.
* WebSocket: `indicators` listed on a `subscribe` message produce `indicator`
  messages after each `candle` message ([real-time](05-realtime.md#24-server--client)).

## 6. Verification (FR-IND-02)

1. **Reference fixtures** live in `testdata/indicators/`:
   * Input datasets: synthetic random walks with fixed seeds (including flat
     stretches, gaps, extreme values and very small prices), plus a real-data
     sample where the source's terms permit redistribution (ADR-0006 rule 6).
     Each dataset has ≥ 5,000 bars.
   * The datasets are written by a Go generator in `tools/refgen/`, with no real
     market data.
   * Expected outputs come from **TA-Lib**: the tests call the official pure-Go
     module (`ta-lib.github.io/go`, BSD-3-Clause, pinned in `go.mod`) with every
     unstable period at 0. It is imported only from `_test.go` files, so the
     release binary does not contain it. TA-Lib is a test reference, not the
     engine. Where a TA-Lib function follows another convention than §3.1 (HMA's
     √length rounding, Keltner's EMA seed, Ichimoku's warm-up), the reference is
     built from TA-Lib parts or kept as a formula fixture, and a test records the
     difference.
   * Indicators without a TA-Lib equivalent that follows our conventions
     (Ichimoku, MFI) get committed fixtures from an independent implementation
     of the documented formula, written separately (different author or
     different language) and reviewed against a cited published source, by a
     script in `tools/refgen/`.
     [`tools/refgen/README.md`](../../tools/refgen/README.md) says how to
     regenerate them.
2. **Tolerance:** after warm-up, `|actual − expected| ≤ 1e-9 × max(s, |expected|)`,
   where `s` is 1 for an indicator with a fixed `range` (RSI's 0–100) and otherwise
   the bar's absolute close. The bound then stays relative at every price, however
   small, and for outputs that cross zero. Warm-up outputs must be `null` exactly
   where the reference has no value.
3. **Path equivalence:** every test runs (a) full replay, (b) live simulation
   (each bar sent through multiple `Update` calls with partial OHLC, then `Close`),
   and (c) restart from a snapshot. All three outputs must be identical, bit for bit.
4. **Fuzzing:** Go native fuzz tests feed random but valid candles and assert no
   panics, no infinities, and that `Update` is idempotent.
5. **Benchmarks:** `BenchmarkIndicator/<id>` tracks ns per update. CI fails on a
   regression greater than 20% versus `main` (benchstat comparison in the nightly
   job).

## 7. Custom indicators (M4)

User scripts implement the same `Indicator` contract through the script runtime
([ADR-0011](../adr/0011-scripting-engine.md)). They are versioned, owned by a
user, and sandboxed. They are cached and shared exactly like built-ins, but are
isolated per owner unless explicitly shared.
