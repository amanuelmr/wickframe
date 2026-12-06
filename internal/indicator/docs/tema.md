# Triple Exponential Moving Average (`tema`)

Patrick Mulloy's moving average with less lag than [DEMA](dema.md): three
EMAs chained, combined so that their lags cancel.

## Formula

With `EMA` as on the [EMA](ema.md) page (seeded with the SMA of its first
`length` inputs):

```text
E1_t   = EMA(x, length)_t
E2_t   = EMA(E1, length)_t      over E1's values, from its first one
E3_t   = EMA(E2, length)_t      over E2's values, from its first one
TEMA_t = 3·E1_t − 3·E2_t + E3_t
```

The terms are added in that order, as TA-Lib does.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 9 | 1–1000 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

`3·(length - 1)` bars: `length - 1` before each EMA's first value.

## Settle period

Three times the EMA's: `3·⌈ln(1e-12) / ln(1 − α)⌉` with `α = 2 / (length + 1)`,
2,073 bars for `length` 50. The three EMAs are chained, so the settle periods
add (06 §2.3).

## Outputs

| Output | Kind |
|---|---|
| `tema` | line |

## Reference

TA-Lib `TEMA`, with its unstable period at 0.
