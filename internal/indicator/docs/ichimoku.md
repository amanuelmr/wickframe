# Ichimoku Cloud (`ichimoku`)

Goichi Hosoda's Ichimoku Kinko Hyo: the midpoints of three ranges, two of them
projected ahead as a cloud, and the close projected back.

## Formula

With `mid(n)_t = (highest high + lowest low) / 2` over the last `n` bars, the
current one included:

```text
conversion_t = mid(conversion)_t
base_t       = mid(base)_t
spanA_t      = (conversion_t + base_t) / 2
spanB_t      = mid(spanB)_t
lagging_t    = close_t
```

Each value belongs to the bar it is computed at. The chart draws `spanA` and
`spanB` `displacement − 1` bars ahead of that bar, past the newest one, and
`lagging` as many bars behind it, as TradingView does. The shift is counted in
bars, so it moves the same distance across a gap.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `conversion` | integer | 9 | 1–500 |
| `base` | integer | 26 | 1–500 |
| `spanB` | integer | 52 | 1–500 |
| `displacement` | integer | 26 | 1–500 |

`displacement` changes only where the spans are drawn, not their values.

## Warm-up

Each line has values once its window is full, so the warm-up is
`max(conversion, base, spanB) − 1` bars, 51 with the defaults; `spanA` has
values after `max(conversion, base) − 1` and `lagging` from the first bar.

## Settle period

0: every value comes from a finite window.

## Outputs

| Output | Kind | Drawn |
|---|---|---|
| `conversion` | line | at its bar |
| `base` | line | at its bar |
| `spanA` | line | `displacement − 1` bars ahead |
| `spanB` | line | `displacement − 1` bars ahead |
| `lagging` | line | `displacement − 1` bars behind |

## Reference

The fixtures compute the formula above in `tools/refgen/refgen.py`, each range
taken from its window directly. TA-Lib's `ICHIMOKU` starts every line at the
longest window's first value and takes no window under 2, so it is not the
reference; a test checks that the two agree wherever both have a value.
