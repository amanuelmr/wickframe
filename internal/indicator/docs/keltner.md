# Keltner Channels (`keltner`)

A channel around an exponential moving average, as wide as a multiple of the
average true range. This is the modern form popularised by Linda Raschke;
Chester Keltner's original used a 10-day SMA of the typical price and its
average high-low range.

## Formula

With `EMA` as on the [EMA](ema.md) page and `ATR` as on the [ATR](atr.md) page:

```text
middle_t = EMA(x, length)_t
upper_t  = middle_t + mult·ATR(atrLength)_t
lower_t  = middle_t − mult·ATR(atrLength)_t
```

The defaults give EMA(20) ± 2 × ATR(10). The EMA reads the `source` price, and
the ATR the high, low and close.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 20 | 1–1000 |
| `atrLength` | integer | 10 | 1–500 |
| `mult` | number | 2 | 0.1–10 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

`max(length − 1, atrLength)` bars: the channel, middle line included, has
values once both the EMA and the ATR do. 19 bars with the defaults.

## Settle period

The EMA and the ATR run side by side, so the channel has settled when the
later of them has: the larger of `(length − 1) + EMA settle` and
`atrLength + ATR settle`, less the warm-up. Each part's settle period is the
least `n` with `(1 − α)^n < 1e-12`, with `α = 2 / (length + 1)` for the EMA and
`1 / atrLength` for the ATR. With the defaults the EMA settles last: 296 bars
against the ATR's 273, so the settle period is 296 − 19 = 277 bars.

## Outputs

| Output | Kind |
|---|---|
| `upper` | line |
| `middle` | line |
| `lower` | line |

## Reference

TA-Lib `EMA` and `ATR`, both with their unstable periods at 0, combined as
above. TA-Lib's own `KC` differs in its early values: it starts its EMA of the
typical price at the channel's first bar, seeded with the mean of the `length`
prices before it, where this one starts at bar `length − 1`. A test checks that
difference.
