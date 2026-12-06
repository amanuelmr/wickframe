# Double Exponential Moving Average (`dema`)

Patrick Mulloy's moving average with less lag than an EMA of the same length:
twice the EMA, less an EMA of that EMA.

## Formula

With `EMA` as on the [EMA](ema.md) page (seeded with the SMA of its first
`length` inputs):

```text
E1_t   = EMA(x, length)_t
E2_t   = EMA(E1, length)_t      over E1's values, from its first one
DEMA_t = 2·E1_t − E2_t
```

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 9 | 1–1000 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

`2·(length - 1)` bars: `length - 1` before `E1`'s first value, and `length - 1`
more before `E2`'s.

## Settle period

Twice the EMA's: `2·⌈ln(1e-12) / ln(1 − α)⌉` with `α = 2 / (length + 1)`,
1,382 bars for `length` 50. The two EMAs are chained, so the settle periods
add (06 §2.3). After them the starting state's weight, `(1 + α·n)·(1 − α)^n`
for the second EMA, is below 1e-21.

## Outputs

| Output | Kind |
|---|---|
| `dema` | line |

## Reference

TA-Lib `DEMA`, with its unstable period at 0.
