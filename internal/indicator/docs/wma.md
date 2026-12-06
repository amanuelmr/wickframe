# Weighted Moving Average (`wma`)

A moving average whose weights fall linearly: the newest price weighs
`length`, the one before it `length - 1`, and the oldest in the window 1.

## Formula

For bar *t* with source price *xₜ* and `n = length`:

```text
WMA_t = (n·x_t + (n-1)·x_{t-1} + … + 1·x_{t-n+1}) / (n·(n+1)/2)
```

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 9 | 1–1000 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

`length - 1` bars: the first value is on the bar that completes the first window.

## Settle period

0: a value depends only on its window, not on where the computation started.

## Outputs

| Output | Kind |
|---|---|
| `wma` | line |

## Numerical method

Two running sums over the last `length - 1` closed prices give each value in
O(1): the plain sum `S` and the weighted sum `W`. When a price closes, every
older price loses one weight, which drops the one leaving the window, so
`W ← W − S + (n−1)·x` and `S ← S + x − x_leaving`. Both are Neumaier
compensated sums, as in [SMA](sma.md), and each product `(n−1)·x` is added
exactly, as the rounded product and its rounding error (from a fused
multiply-add). A large price that leaves the window then leaves no error
behind.

## Reference

TA-Lib `WMA`. The fixtures call it on each window alone, because its running
sums drift like SMA's (see `tools/refgen`).
