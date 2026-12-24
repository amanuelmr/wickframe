# Money Flow Index (`mfi`)

Gene Quong and Avrum Soudack's volume-weighted RSI: the share of the last
`length` bars' money flow that came on bars whose typical price rose.

## Formula

With `tp = (high + low + close) / 3` and the money flow `mf_t = tp_t · volume_t`,
over the last `length` bars after the first:

```text
positive_t = the sum of mf over the bars whose tp rose from the bar before
negative_t = the sum of mf over the bars whose tp fell
MFI_t      = 100 · positive_t / (positive_t + negative_t)
```

A bar whose typical price is unchanged counts as neither. A window with no flow
either way is the neutral 50, as RSI is (06 §3.1). TA-Lib gives 0 whenever the
window's flow is less than 1, which would make MFI 0 for any instrument whose
price times volume is small; Wickframe does not follow it there.

## Parameters

| Param | Type | Default | Bounds |
|---|---|---|---|
| `length` | integer | 14 | 2–500 |

## Warm-up

`length` bars: `length` changes of the typical price need `length + 1` bars.

## Settle period

0: every value comes from a finite window.

## Outputs

| Output | Kind |
|---|---|
| `mfi` | line |

Drawn in a pane of its own from 0 to 100, with guides at 20 and 80.

## Reference

The fixtures compute the formula above, each window summed exactly, in
`tools/refgen/refgen.py`, and check that it agrees with TA-Lib `MFI`, within
1e-9 relative, wherever the window's flow is at least 1. TA-Lib keeps running
sums, which lose up to 2.8e-2 relative on the extreme dataset's prices, so the
check skips that dataset; on the others the two agree to 1e-12.
