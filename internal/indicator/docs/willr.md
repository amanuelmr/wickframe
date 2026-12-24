# Williams %R (`willr`)

Larry Williams' oscillator: where the close sits below the highest high of the
last `length` bars, from 0 at the high to −100 at the low.

## Formula

Over the last `length` bars, the current one included:

```text
%R_t = −100 · (highest high − close_t) / (highest high − lowest low)
```

A window with no range has a value of 0, as TA-Lib gives.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 14 | 2–500 |

## Warm-up

`length − 1` bars.

## Settle period

0: every value comes from a finite window.

## Outputs

| Output | Kind |
|---|---|
| `r` | line |

Drawn in a pane of its own from −100 to 0, with guides at −20 and −80.

## Reference

TA-Lib `WILLR`.
