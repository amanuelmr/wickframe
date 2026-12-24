# Parabolic SAR (`sar`)

Welles Wilder's stop and reverse: a trailing stop under a rising market or
over a falling one, which closes in on price faster as the trend makes new
extremes and switches sides when price crosses it.

## Formula

In a long trend the SAR of the next bar is

```text
SAR_{t+1} = SAR_t + af · (EP − SAR_t)
```

held at or below the lows of bars `t` and `t − 1`, where `EP` is the highest
high of the trend and `af` starts at `acceleration`, rising by `acceleration`
with each new high up to `maximum`. A short trend mirrors it with the lowest
low, held at or above the highs. When a bar's low reaches a long trend's SAR
(or its high a short one's), the trend reverses: that bar's SAR is the old
`EP`, held outside the range of it and the bar before, `af` starts again and
`EP` is the bar's extreme.

The first trend, at the second bar, is long unless the low fell further than
the high rose from the first bar, and starts from the first bar's low (or
high). This follows TA-Lib's SAR step for step, including on reversal bars,
where implementations differ.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `acceleration` | number | 0.02 | 0.01–1 |
| `maximum` | number | 0.2 | 0.01–1 |

An acceleration above the maximum starts at the maximum, as in TA-Lib.
TradingView's start, increment and maximum default to the same values. The
acceleration has a floor of 0.01 because a smaller one forgets its start too
slowly for the settle period below.

## Warm-up

1 bar.

## Settle period

1100 bars, an **empirical** bound. SAR has no closed-form settle period: a run
from another starting bar agrees with one from the first bar only once both
have passed the same reversal, and a long flat or one-way stretch postpones
that without limit. The bound is about twice the worst measured: for every
7th starting bar, the number of bars until a run from it agrees for good, within
the reference tolerance, with a run from the first bar.

| Data | 0.02 / 0.2 worst (mean) | 0.01 / 0.1 worst (mean) | 0.1 / 1 worst (mean) |
|---|---|---|---|
| normal | 92 (19.1) | 145 (35.7) | 26 (4.5) |
| flat | 517 (49.8) | 524 (62.4) | 490 (22.6) |
| gaps | 125 (26.2) | 285 (48.9) | 39 (5.5) |
| extreme | 211 (37.8) | 305 (64.4) | 53 (6.1) |
| tiny | 122 (20.1) | 142 (35.6) | 24 (4.8) |
| 20 random sets of 3,000 bars | 126 (17.7) | 137 (21.7) | 44 (9.6) |

The datasets are those of the reference fixtures; the random sets are built
like the fuzz test's candles. A test checks the bound on all of them at
0.02 / 0.2 and 0.01 / 0.1.

Where a market goes longer than that without a reversal, the values a chart
shows near the start of a range it loaded may differ from those of another
chart, or of an alert, that started computing at a different bar, until the
next reversal.

## Outputs

| Output | Kind |
|---|---|
| `sar` | dots |

Drawn over the candles as a dot per bar.

## Reference

TA-Lib `SAR`.
