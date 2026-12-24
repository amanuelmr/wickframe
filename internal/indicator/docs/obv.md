# On Balance Volume, anchored (`obv`)

Joe Granville's running total of volume, added on bars that close up and
subtracted on bars that close down, here started over at each anchor period.

## Formula

```text
OBV_t = 0                         at the first bar of an anchor period
OBV_t = OBV_{t−1} + volume_t      if close_t > close_{t−1}
OBV_t = OBV_{t−1} − volume_t      if close_t < close_{t−1}
OBV_t = OBV_{t−1}                 otherwise
```

## Why it is anchored

The usual OBV runs from the first bar of history, so its level depends on
where history starts. Wickframe computes each range of a chart on its own
(06 §4), so such a total would jump where one range meets the next. Starting
over at each anchor period makes every value depend only on the bars of its
period, so the chart, its older pages and alerts all agree. The shape within
a period, and its divergences from price, are the usual OBV's.

## Anchor

`session`, `week` (the default) or `month`, as on the [VWAP](vwap.md) page.
Choose a period longer than the chart's bars: on a weekly or monthly chart with
the week anchor, or a daily chart with the session anchor, each bar is its own
period and OBV is 0 on every bar.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `anchor` | session, week, month | week | |

## Warm-up

0 bars.

## Settle period

0 bars after the start of the anchor period, as for [VWAP](vwap.md).

Where the source keeps no bars back to the start of a period, as Kraken's 720
bars on a short chart, the period's values start from its first available bar.

## Outputs

| Output | Kind |
|---|---|
| `obv` | line |

## Reference

TA-Lib `OBV`, computed over each anchor period's bars, less that period's
first volume: TA-Lib starts its total at the first bar's volume, and this OBV
at 0.
