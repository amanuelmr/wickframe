# Volume Weighted Average Price (`vwap`)

The average price of the volume traded since the start of the anchor period.

## Formula

Over the bars from the first of the anchor period to the current one:

```text
VWAP_t = Σ (x_i · volume_i) / Σ volume_i
```

`x` is the `source` price, `hlc3` by default. Both sums are compensated
(06 §3.1). Before any volume has traded in the period, VWAP has no value.

## Anchor

The average starts over at the open of each anchor period (06 §3.1):

| Anchor | Period |
|---|---|
| `session` | the UTC day, which is the session of a 24x7 market |
| `week` | the UTC week from Monday 00:00 |
| `month` | the UTC month |

A market with a trading session, such as equities, will start its sessions at
the regular-session open its source gives; the period comes from one function
the indicator is built with, so that changes no indicator code.

On a daily or longer chart each bar is its own session, so a session VWAP
equals the bar's `hlc3`, as TradingView's session anchor does. Choose the week
or month there.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `anchor` | session, week, month | session | |
| `source` | close, open, high, low, hl2, hlc3, ohlc4 | hlc3 | |

## Warm-up

0 bars.

## Settle period

0 bars after the start of the anchor period: a value depends on every bar of
its period and on none before it. The series cache computes a range from the
start of the period its first bar is in, rather than a fixed number of bars
before it (06 §4).

Where the source keeps no bars back to the start of a period, as Kraken's 720
bars on a short chart, the period's values start from its first available bar.

## Outputs

| Output | Kind |
|---|---|
| `vwap` | line |

## Reference

TA-Lib `VWAP`, called on each anchor period's bars. It weights the typical
price, so the tests pass the source price as the high, low and close.
