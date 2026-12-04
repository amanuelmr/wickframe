# Exponential Moving Average (`ema`)

A moving average that weights recent prices more, with weights decaying
geometrically.

## Formula

With `k = 2 / (length + 1)`:

```text
EMA_t = (x_0 + … + x_{length-1}) / length    for t = length - 1 (the seed)
EMA_t = k · x_t + (1 - k) · EMA_{t-1}         for t ≥ length
```

The seed is the SMA of the first `length` prices (06 §3.1). As in TA-Lib, `1 - k`
is computed as `(length - 1) / (length + 1)` and `k` as one minus that, so that
the two weights add up to exactly 1 and a flat series stays flat. Each step is a
single fused multiply-add, `(1 - k) · EMA_{t-1} + (k · x_t)`, which Go rounds
the same way on every platform.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 9 | 1–1000 |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | close | |

## Warm-up

`length - 1` bars.

## Outputs

| Output | Kind |
|---|---|
| `ema` | line |

## Reference

TA-Lib `EMA`, with its unstable period at 0.
