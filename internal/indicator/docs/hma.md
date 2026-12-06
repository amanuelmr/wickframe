# Hull Moving Average (`hma`)

Alan Hull's moving average, which follows the price closely and still
smooths: a short WMA's lead over a long one is added back to the long one,
and the result smoothed by a WMA over the square root of the length.

## Formula

With `WMA` as on the [WMA](wma.md) page and `n = length`:

```text
D_t   = 2·WMA(x, ⌊n/2⌋)_t − WMA(x, n)_t
HMA_t = WMA(D, round(√n))_t      over D's values, from its first one
```

`⌊n/2⌋` is integer division, rounded down: 4 for `length` 9. `round(√n)` rounds
to the nearest integer; `√n` is never exactly half-way for an integer `n`. For
`length` 9 the smoothing is over 3 bars, and for 220 over 15.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 9 | 2–1000 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

`length` starts at 2, so that the short WMA has at least one bar.

## Warm-up

`(length − 1) + (round(√length) − 1)` bars: `D` has its first value when the
long WMA does, and the smoothing needs `round(√length)` of them. 10 bars for
`length` 9.

## Settle period

0: every part is a finite window, so a value depends only on the last
`length + round(√length) − 1` prices.

## Outputs

| Output | Kind |
|---|---|
| `hma` | line |

## Numerical method

The three WMAs are computed as on the [WMA](wma.md) page, in O(1) per bar.

## Reference

TA-Lib has no HMA. The fixtures compute the formula above in
`tools/refgen/refgen.py`, with each WMA summed exactly on its window alone
(`math.fsum`).
