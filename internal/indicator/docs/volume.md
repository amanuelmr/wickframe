# Volume (`volume`)

Each bar's volume in a pane of its own, with a moving average of it.

## Formula

```text
volume_t = volume of bar t
ma_t     = SMA(volume, length)_t
```

`SMA` is as on the [SMA](sma.md) page. A `length` of 0 draws no average.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 20 | 0–1000 |

## Warm-up

`length − 1` bars for the average; the volume itself has no warm-up.

## Settle period

0.

## Outputs

| Output | Kind |
|---|---|
| `volume` | volume |
| `ma` | line |

A `volume` output is drawn as a column per bar in the muted up or down colour
of its candle, as the price pane's volume is. While this indicator is on, the
chart hides the volume at the bottom of the price pane, so volume is not drawn
twice.

## Reference

TA-Lib `SMA` for the average.
