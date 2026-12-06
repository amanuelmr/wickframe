# Volume-Weighted Moving Average (`vwma`)

A moving average that weights each price by its bar's volume.

## Formula

For bar *t* with source price *xₜ*, volume *vₜ* and `n = length`:

```text
VWMA_t = (x_{t-n+1}·v_{t-n+1} + … + x_t·v_t) / (v_{t-n+1} + … + v_t)
```

A window in which no bar has volume has no value (`null`).

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 20 | 1–1000 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

`length - 1` bars: the first value is on the bar that completes the first window.

## Settle period

0: a value depends only on its window, not on where the computation started.

## Outputs

| Output | Kind |
|---|---|
| `vwma` | line |

## Numerical method

Running sums of `x·v` and of `v` over the last `length - 1` closed bars give
each value in O(1). Both are Neumaier compensated sums, as in [SMA](sma.md),
and each product is added exactly, as in [WMA](wma.md). Whether a window has
volume is decided by counting its bars with volume, not by the volume sum: after
a very large volume leaves, the sum can come back to a rounding residue such as
3e-11 instead of 0.

## Reference

TA-Lib has no VWMA. The fixtures compute the formula above in
`tools/refgen/refgen.py`, on each window alone, with exactly rounded sums
(`math.fsum`).
