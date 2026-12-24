# Average Directional Index (`adx`)

Welles Wilder's directional movement system: the strength of a trend (ADX),
and the upward and downward directional indicators (+DI, −DI) it comes from.

## Formula

For each bar after the first, with `up = high_t − high_{t−1}` and
`down = low_{t−1} − low_t`:

```text
+DM_t = up    if up > down and up > 0,     else 0
−DM_t = down  if down > up and down > 0,   else 0
TR_t  = max(high_t − low_t, |high_t − close_{t−1}|, |low_t − close_{t−1}|)
```

`+DM`, `−DM` and `TR` are summed over the first `length − 1` bars after the
first, then smoothed as Wilder does (06 §3.1), `S_t = S_{t−1} − S_{t−1} / length + v_t`:

```text
+DI_t = 100 · S(+DM)_t / S(TR)_t
−DI_t = 100 · S(−DM)_t / S(TR)_t
DX_t  = 100 · |+DI_t − −DI_t| / (+DI_t + −DI_t)
ADX   = the mean of the first length DX values, then
ADX_t = (ADX_{t−1} · (length − 1) + DX_t) / length
```

As in TA-Lib, a directional indicator with no true range is 0, and a bar whose
DX has a zero denominator leaves ADX unchanged. In a flat stretch the smoothed
true range and directional movements shrink together, so the DIs keep their
values until the true range underflows to 0. TradingView sets the DI length and the ADX smoothing separately, each
14 by default; here one `length` sets both.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 14 | 2–500 |

## Warm-up

+DI and −DI have values after `length` bars and ADX after `2 · length − 1`, so
the warm-up is `2 · length − 1` bars, 27 with the defaults.

## Settle period

The directional indicators settle as Wilder smoothing does, `settle(1 / length)`
bars after their first value, and ADX, which smooths them, as many bars again:
`2 · settle(1 / length) − (length − 1)` bars after the warm-up, 733 with the
defaults.

## Outputs

| Output | Kind |
|---|---|
| `adx` | line |
| `plusDI` | line |
| `minusDI` | line |

Drawn in a pane of its own from 0 to 100.

## Reference

TA-Lib `ADX`, `PLUS_DI` and `MINUS_DI`.
