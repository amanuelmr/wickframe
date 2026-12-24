# Stochastic (`stoch`)

George Lane's oscillator: where the close sits in the range of the last
`length` bars, from 0 at the lowest low to 100 at the highest high.

## Formula

Over the last `length` bars, the current one included:

```text
raw_t = 100 · (close_t − lowest low) / (highest high − lowest low)
k_t   = SMA(raw, smoothK)_t
d_t   = SMA(k, smoothD)_t
```

A window with no range (highest high equals lowest low) has a raw value of 0,
as TA-Lib gives. The defaults, 14, 1 and 3, are the fast %K with a 3-bar %D,
TradingView's default; TA-Lib's own default is 5, 3 and 3.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 14 | 1–500 |
| `smoothK` | integer | 1 | 1–100 |
| `smoothD` | integer | 3 | 1–100 |

## Warm-up

`%K` has values after `length + smoothK − 2` bars and `%D` `smoothD − 1` bars
later: `length + smoothK + smoothD − 3` bars, 15 with the defaults.

## Settle period

0: every value comes from a finite window.

## Outputs

| Output | Kind |
|---|---|
| `k` | line |
| `d` | line |

Drawn in a pane of its own from 0 to 100, with guides at 20 and 80.

## Reference

TA-Lib `STOCH` with simple moving averages (`slowk_matype` and `slowd_matype`
0). TA-Lib leaves `%K` empty until `%D` has a value, so the fixtures take `%K`
from `STOCH` with a `%D` smoothing of 1.
