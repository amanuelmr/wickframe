# Donchian Channels (`donchian`)

Richard Donchian's price channel: the highest high and the lowest low of the
last `length` bars, and the line half-way between them.

## Formula

For bar *t* with `n = length`, the window includes bar *t* itself:

```text
upper_t  = max(H_{t-n+1}, …, H_t)
lower_t  = min(L_{t-n+1}, …, L_t)
middle_t = (upper_t + lower_t) / 2
```

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 20 | 2–1000 |

The channel reads the highs and lows, so it has no `source`. `length` starts
at 2, as TA-Lib's `MAX` and `MIN` do, so that every length is checked against
the reference.

## Warm-up

`length − 1` bars: the first values are on the bar that completes the first
window.

## Settle period

0: the values depend only on their window, not on where the computation started.

## Outputs

| Output | Kind |
|---|---|
| `upper` | line |
| `middle` | line |
| `lower` | line |

## Numerical method

Two monotonic deques, one for the highs and one for the lows, hold the bars of
the last `length − 1` closed bars that can still become the window's extreme.
Each bar is pushed and dropped once, so a closed bar costs O(1) amortised, and
a forming bar compares its own high and low with the deques' fronts in O(1).
No arithmetic touches the highs and lows, so `upper` and `lower` are exactly a
bar's high and low.

## Reference

TA-Lib `MAX` of the highs and `MIN` of the lows. TA-Lib has no Donchian
function, so the fixtures compute `middle` from those two in
`tools/refgen/refgen.py`.
