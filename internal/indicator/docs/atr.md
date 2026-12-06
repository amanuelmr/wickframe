# Average True Range (`atr`)

J. Welles Wilder's measure of volatility: the true range of each bar,
smoothed.

## Formula

The true range of bar *t* is its high-low range, stretched to the previous
close when the bar gapped away from it:

```text
TR_t = max(H_t − L_t, |H_t − C_{t-1}|, |L_t − C_{t-1}|)      for t ≥ 1
```

The first bar has no previous close and no true range. With `n = length`, the
ATR uses Wilder smoothing (06 §3.1), seeded as TA-Lib does with the simple
average of the first `n` true ranges:

```text
ATR_n = (TR_1 + … + TR_n) / n
ATR_t = (ATR_{t-1}·(n − 1) + TR_t) / n      for t > n
```

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 14 | 1–500 |

The ATR reads the high, low and close, so it has no `source`.

## Warm-up

`length` bars: the first bar has no true range, and the seed needs `length` of
them.

## Settle period

Each bar multiplies the weight of everything before it by `1 − α`, with
`α = 1 / length`. The settle period is the least `n` with `(1 − α)^n < 1e-12`,
`⌈ln(1e-12) / ln(1 − α)⌉`: 373 bars for `length` 14, and 0 for `length` 1.

## Outputs

| Output | Kind |
|---|---|
| `atr` | line, drawn in a pane of its own |

## Reference

TA-Lib `ATR`, with its unstable period at 0.
