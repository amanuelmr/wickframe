# Moving Average Convergence Divergence (`macd`)

Gerald Appel's momentum indicator: the gap between a fast and a slow
exponential moving average, a signal line that smooths it, and their
difference.

## Formula

With `EMA` as on the [EMA](ema.md) page, each seeded with the SMA of its first
`length` values:

```text
macd_t      = EMA(x, fast)_t − EMA(x, slow)_t
signal_t    = EMA(macd, signal)_t
histogram_t = macd_t − signal_t
```

The signal line starts at the first MACD value, so its seed is the mean of the
first `signal` MACD values.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `fast` | integer | 12 | 1–500 |
| `slow` | integer | 26 | 1–500 |
| `signal` | integer | 9 | 1–500 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

The MACD line has values after `max(fast, slow) − 1` bars, and the signal line
and histogram `signal − 1` bars later: `max(fast, slow) + signal − 2` bars, 33
with the defaults. The MACD line is drawn from bar 25.

## Settle period

The MACD line settles when the later of its EMAs does, the larger of
`(fast − 1) + settle(2 / (fast + 1))` and `(slow − 1) + settle(2 / (slow + 1))`,
and the signal line `settle(2 / (signal + 1))` bars after that, less the
warm-up. With the defaults: 385 + 124 − 33 = 476 bars.

## Outputs

| Output | Kind |
|---|---|
| `macd` | line |
| `signal` | line |
| `histogram` | histogram |

## Reference

TA-Lib `EMA`: the fixtures take the MACD line as the difference of two TA-Lib
EMAs, and the signal line as the TA-Lib EMA of it. TA-Lib's own `MACD` differs
in its early values: it starts the fast EMA at the slow EMA's first bar, seeded
with the mean of the `fast` prices before it, and leaves the MACD line empty
until the signal line has a value. On the defaults its values agree with these
within the reference tolerance from bar 194 at the latest on the reference
datasets (136 on normal, 160 on gaps, 194 on extreme), as the fast EMAs' two
seeds fade by a factor of 11/13 a bar.
