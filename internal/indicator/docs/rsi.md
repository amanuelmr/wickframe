# Relative Strength Index (`rsi`)

Wilder's momentum oscillator: the share of recent price movement that was upward,
from 0 to 100.

## Formula

For each bar after the first, with `d_t = x_t - x_{t-1}`:

```text
gain_t = max(d_t, 0)
loss_t = max(-d_t, 0)
```

The averages are seeded with the simple average of the first `length` gains and
losses, then smoothed with Wilder's factor `1 / length` (06 §3.1):

```text
AG = (gain_1 + … + gain_length) / length                 at bar length
AG_t = (AG_{t-1} · (length - 1) + gain_t) · (1 / length)  after it
```

`AL` is the same for losses. Then:

```text
RSI_t = 100 · AG_t / (AG_t + AL_t)
```

This equals the usual `100 - 100 / (1 + AG/AL)` without dividing by `AL`, so
only gains give 100 and no division by zero occurs. When `AG + AL` is 0, no
price has changed since the first bar and RSI is the neutral 50, as TA-Lib
gives since 0.8. Earlier TA-Lib versions gave 0, which reads as extremely
oversold.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 14 | 2–500 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

`length` bars: `length` price changes need `length + 1` bars.

## Settle period

Wilder smoothing multiplies the weight of the average gain and loss before
each bar by `1 − α`, with `α = 1 / length`, so the values never quite forget
the bar the computation started at. The settle period is the least `n` with
`(1 − α)^n < 1e-12`, that is `⌈ln(1e-12) / ln(1 − α)⌉` bars after the
warm-up: 373 for `length` 14.

## Outputs

| Output | Kind | Range | Levels |
|---|---|---|---|
| `rsi` | line, separate pane | 0–100 | 30, 70 |

## Reference

TA-Lib `RSI`, with its unstable period at 0.
