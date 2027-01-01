---
status: proposed
date: 2027-01-01
decision-makers: "@amanuelmr"
---

# ADR-0021: Backtesting indicator and script signals on stored bars

## Context and Problem Statement

Users who set alerts on indicator conditions want to know how those conditions
would have done in the past. The M4 roadmap asks for a backtesting design. The
risk is a backtester that looks right and is wrong: one that fills at prices it
could not have seen, mixes adjusted and raw prices, or reports metrics nobody can
reproduce. How should Wickframe simulate signals on its stored history without
drifting into order execution, which the vision excludes?

## Decision Drivers

* Correctness first (quality goal Q1): no lookahead, reproducible results.
* One indicator engine for charts, alerts, scripts and backtests (ADR-0010).
* Reuse the script sandbox and its limits ([ADR-0018](0018-user-script-engine.md)).
* The vision's non-goals: no orders, no funds, no advice.
* Cost on a personal install: a run over 100,000 bars should take seconds.

## Considered Options

* **A simulator in Wickframe** over stored bars, driven by alert-style conditions
  or script signal plots.
* **Export only**: export bars and indicator series (FR-DATA-15) and leave
  backtesting to external tools.
* **Embed an existing backtesting library.** The mature ones are Python, which
  would need a second runtime. The Go ones have little adoption.

## Decision Outcome

Proposed option: **a simulator in Wickframe.** It reuses the indicator engine and
the script worker, so a backtest computes exactly the values the chart and alerts
show. Export stays available for anything beyond this scope.

### Scope

One instrument, one timeframe and one strategy per run, over bars already stored
or loadable through the normal cache-first history path. A strategy is one of:

* **Conditions**: entry and exit conditions built like alert conditions
  (07-alerts §2), such as "EMA(20) crosses above EMA(50)", validated and
  evaluated by the same pure state machine, with the `once_per_bar_close` policy.
* **A script**: a user script whose plots include signal outputs (a new output
  kind, `signal`: 1 to enter long, −1 to enter short, 0 to go flat, NaN for no
  change). Scripts stay indicators. There is no order API inside them.

Positions are long, short or flat, with one position at a time and no pyramiding.
Size is a fixed quantity or a fixed fraction of equity, with no leverage.

### Fill model

* Signals are read on **closed bars only**. A signal on bar *t* fills at bar
  *t+1*'s **open** (the default) or its **close** (a setting). A fill never uses
  bar *t*'s own prices.
* If bar *t+1* is missing, because of a gap or a period with no trades, the fill
  uses the next stored bar. A signal on the last bar is reported as unfilled.
* **Slippage** moves each fill against the trade by a setting in basis points
  (default 0) or ticks of the instrument's tick size.
* **Fees** are a percentage of notional plus a fixed amount per fill, both
  defaulting to 0 and shown in the results.
* There are no partial fills, no volume limits and no intrabar stops in the first
  version. Stop-loss and take-profit orders, filled against the next bars' high
  and low, are a possible follow-up.

### Avoiding lookahead

* **Closed bars only.** The simulator feeds indicators with `Close` in bar order
  and never calls `Update`. A bar counts only after the source closed it, and
  bars still forming at the end of the range are dropped.
* **Warm-up.** Signals are ignored until every indicator the strategy uses has
  passed its warm-up (NaN means not ready, as in alerts).
* **Adjusted and raw series stay separate** (FR-DATA-12, 04-market-data §9).
  Fills, cash and P&L always use **raw** bars, the prices that traded. On a
  split's ex-date, the position's quantity is multiplied by the ratio. On a
  dividend's ex-date, the cash dividend is credited (or charged for a short).
  Signals are computed on `raw` bars by default, as alerts are (07-alerts §2), or
  on `split` bars to match an adjusted chart, never on `split_div`, whose factors
  depend on closes before later ex-dates. `split` rescales earlier prices by later
  splits, which leaves returns unchanged but moves price levels, so a threshold
  such as "close above 50" can differ from what traded; the form says so. The two series are joined by bar time, each with its own
  cache entry, and the adjustment token of the signal series is recorded with the
  result.
* **No future data in the range.** The run's range ends at its last closed bar.
  History loaded after the run starts is not added to it.

### Results

Each run records its inputs: instrument, timeframe, range, strategy (condition
text or script ID and version), params, fill settings, adjustment token, and the
versions of the indicators it used. Given the same stored bars, a run repeats bit
for bit. It reports:

* The equity curve per bar and the list of trades (entry and exit time, price,
  quantity, fees, P&L).
* Net profit and return, CAGR, and buy-and-hold return over the same bars.
* Maximum drawdown, in value and percent, with its dates.
* Sharpe and Sortino ratios on per-bar returns, with a risk-free rate of 0,
  annualised by bars per year from the instrument's session (365 days for 24x7,
  252 sessions for equities). The method is stated next to the numbers.
* Trade count, win rate, profit factor, average win and loss, average trade and
  exposure (the share of bars in a position).
* Gaps in the range, listed from coverage, so a result on patchy data says so.

The results page carries a fixed notice that past results on stored data do not
predict future ones and are not advice.

### How it reuses the script engine

A script strategy runs in the script worker from ADR-0018, with the same step,
state and memory limits. The host sends the range's bars as one `History` batch
and gets the signal plots back. The simulator then runs in process on the
returned signals and raw bars. The history run budget (2×10^9 steps) applies, so
a backtest cannot use more than a chart load. Condition strategies use the
built-in engine and the alert evaluator directly.

### Running a backtest

`POST /backtests` queues a run and returns 202 with its ID. One run per user at a
time, cancellable, with a maximum of 1,000,000 bars. The run executes under the
supervisor with its own context. `GET /backtests/{id}` returns progress, then the
results, which are stored per owner in a `backtests` table (both dialects) so
they can be compared later. Other users' runs are 404, as for every resource.

### Non-goals

* No broker connection, no order routing, no live or paper trading. Users who
  want execution wire alert webhooks to their own systems, as the vision says.
* No portfolios across instruments, no margin, funding or borrow costs, and no
  tick-level or intrabar simulation.
* No parameter optimisation or sweeps in the first version. They invite
  overfitting and multiply the cost. Revisit with walk-forward testing if users
  ask.
* No survivorship-free universes. Results cover only the instruments and bars the
  user has.

### Consequences

* Good, because backtests, charts and alerts share one engine, so a backtest's
  signals are the alerts the user would have received.
* Good, because the fill and adjustment rules rule out the common lookahead bugs
  by construction.
* Good, because scripts gain backtesting without an order API or a second sandbox.
* Bad, because simple fills (next open, fixed slippage) flatter strategies that
  trade illiquid instruments or react within a bar.
* Bad, because stored results add a table and a retention question (keep the last
  50 runs per user, for example).

### Confirmation

When this ADR is accepted and implemented:

* Lookahead tests: a strategy whose signal depends on bar *t+1* must fail to
  profit on a random walk, and fills are asserted to use *t+1* prices.
* Golden tests: hand-computed trade lists and metrics for small fixtures,
  including a gap before a fill, a split and a dividend inside an open position,
  and a signal on the last bar.
* Determinism: the same run twice gives identical results, in both storage
  dialects.
* Script strategies run the ADR-0018 adversarial suite through the backtest path.

## Pros and Cons of the Options

### A simulator in Wickframe

* Good, because it reuses the indicator engine, alert evaluator and script worker.
* Good, because results match what the chart and alerts showed.
* Bad, because a simulator is a new module to maintain, with its own correctness tests.

### Export only

* Good, because it needs no new code beyond FR-DATA-15.
* Bad, because users must rebuild every indicator and script elsewhere, with
  different conventions, so the results no longer match the chart.

### Embed an existing backtesting library

* Good, because the mature libraries have many features.
* Bad, because they are Python, which would need a second runtime and a second
  indicator engine (against ADR-0010), and the Go options are immature.

## More Information

* Related: [ADR-0010](0010-single-indicator-engine.md), [ADR-0011](0011-scripting-engine.md),
  [ADR-0018](0018-user-script-engine.md), [vision §5](../product/vision.md#5-non-goals),
  [market data §9](../architecture/04-market-data.md#9-corporate-actions-m3).
* Revisit the fill model if users need intrabar stops or volume limits.
