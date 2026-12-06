# Bollinger Bands (`bbands`)

John Bollinger's bands: a simple moving average, with bands a multiple of the
window's standard deviation above and below it.

## Formula

For bar *t* with source price *xₜ*, `n = length` and `k = mult`:

```text
middle_t = (x_{t-n+1} + … + x_t) / n
σ_t      = √( ((x_{t-n+1} − middle_t)² + … + (x_t − middle_t)²) / n )
upper_t  = middle_t + k·σ_t
lower_t  = middle_t − k·σ_t
```

σ is the **population** standard deviation, divided by `n` rather than `n − 1`,
as in TA-Lib and most charting platforms (06 §3.1). The middle band is the
[SMA](sma.md) of the same prices.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 20 | 1–1000 |
| `mult` | number | 2 | 0.1–10 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

The one `mult` sets both bands; TA-Lib's separate up and down multipliers are
both `mult`.

## Warm-up

`length - 1` bars: the first values are on the bar that completes the first
window.

## Settle period

0: the values depend only on their window, not on where the computation started.

## Outputs

| Output | Kind |
|---|---|
| `upper` | line |
| `middle` | line |
| `lower` | line |

## Numerical method

When a bar closes, the mean and the sum of squared deviations of the last
`length − 1` closed prices are recomputed in two passes over the window: the
mean from a compensated sum, then the squared deviations from it. A forming
bar adds its price to those with one Welford step, in O(1).

Closing a bar is therefore O(`length`), not O(1). The usual O(1) methods each
fail on a fixture:

- Running sums of `x` and `x²`, with `σ² = Σx²/n − (Σx/n)²`, cancel to rounding
  noise when the prices barely move. On the `flat` dataset, `length` 200 is off
  by 2e-7 relative.
- Sliding Welford updates, which remove the leaving price from the mean and the
  squared deviations, keep the rounding error of a large price after it has
  left, as a plain running sum does (see [SMA](sma.md)).

## Reference

TA-Lib `BBANDS` with `matype` 0 (SMA) and `nbdevup = nbdevdn = mult`. The
fixtures call it on each window alone, because its running sums drift like
SMA's (see `tools/refgen`).
