# Commodity Channel Index (`cci`)

Donald Lambert's oscillator: how far the typical price is from its moving
average, in units of its mean absolute deviation.

## Formula

With `tp = (high + low + close) / 3` and, over the last `length` bars:

```text
mean_t = (tp_{t−length+1} + … + tp_t) / length
md_t   = (|tp_{t−length+1} − mean_t| + … + |tp_t − mean_t|) / length
CCI_t  = (tp_t − mean_t) / (0.015 · md_t)
```

The constant 0.015 puts most values between −100 and 100. Where the typical
price equals its mean, or the window has no deviation, CCI is 0, as TA-Lib
gives. That includes a window of equal prices, whose mean, once rounded, can
miss them by a unit in the last place. The mean deviation has no running form, so each value sums the window.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 20 | 2–500 |

The default is TradingView's; TA-Lib's is 14. The source is always the typical
price, as in TA-Lib.

## Warm-up

`length − 1` bars.

## Settle period

0: every value comes from a finite window.

## Outputs

| Output | Kind |
|---|---|
| `cci` | line |

Drawn in a pane of its own with guides at 100 and −100.

## Reference

TA-Lib `CCI`.
