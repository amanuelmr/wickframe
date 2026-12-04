# Simple Moving Average (`sma`)

The mean of the last `length` source prices.

## Formula

For bar *t* with source price *xₜ*:

```text
SMA_t = (x_{t-length+1} + … + x_t) / length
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
| `sma` | line |

## Numerical method

Each update adds the new price to a running total and subtracts the price that
leaves the window, so the cost per bar is O(1) whatever the length. The total
is a Neumaier compensated sum. A plain running total keeps the rounding error of
every price that has passed through it. After a price far above the others
leaves the window, the error stays: on the `extreme` dataset, TA-Lib's SMA, which
uses a plain total, is off from the exact window mean by up to 4e-5. The
compensated sum stays within 3e-15 of it.

## Reference

TA-Lib `SMA`. The fixtures call it on each window alone, so that its running
total cannot drift (see `tools/refgen`).
