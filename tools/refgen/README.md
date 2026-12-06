# refgen

Generates the indicator reference fixtures in `testdata/indicators/`
(06-indicators §6). This runs offline: the output is committed, and CI needs
neither Python nor TA-Lib.

| Step | Writes |
|---|---|
| `datagen` (Go) | `datasets/<name>.csv`: 5,000 one-minute bars per dataset, `t,o,h,l,c,v`, seeded random walks with no real market data |
| `refgen.py` (Python, TA-Lib) | `expected/<indicator>/<dataset>.csv`: what TA-Lib computes from each dataset, or for an indicator TA-Lib lacks, what its documented formula gives |

| Dataset | What it exercises |
|---|---|
| `normal` | A plain random walk around 100 |
| `flat` | 300 unchanged bars at the start, then flat stretches shorter and longer than the windows |
| `gaps` | Skipped time between bars, with the price jumping across the skip |
| `extreme` | Fat-tailed moves between 1e-6 and 1e12, where running sums lose precision |
| `tiny` | Prices around 1e-8, below any fixed epsilon |

## Regenerating

```bash
go -C tools run ./refgen/datagen
python3 -m venv /tmp/refgen
/tmp/refgen/bin/pip install --only-binary :all: -r tools/refgen/requirements.txt
/tmp/refgen/bin/python tools/refgen/refgen.py
```

`requirements.txt` pins TA-Lib (C library, BSD-3-Clause), which comes inside the
ta-lib-python wheel (BSD-2-Clause), and numpy. Each expected file starts with a
comment naming the TA-Lib version that wrote it. Every TA-Lib unstable period
is set to 0, so the EMA and RSI seeds are the simple averages in 06 §3.1.

`datagen` uses `math/rand/v2`, whose streams may change between Go releases, so
regenerate the datasets only when you mean to change them, then rerun
`refgen.py`.

Indicators TA-Lib doesn't have (`FORMULAS` in `refgen.py`) get their expected
values from the formula on their page in `internal/indicator/docs/`, written
out plainly in Python with exactly rounded sums (`math.fsum`). Only the source
averages (`hl2`, `hlc3`, `ohlc4`) come from TA-Lib. Their files say so in the
first line.

## Expected-output format

One column per case, headed `<params as a query string>/<output id>`, for
example `length=14&source=close/rsi`. There is one row per dataset bar, and a
cell is empty where the reference gives no value. The Go tests build each case through
the registry, so adding an indicator means adding its cases to `CASES` in
`refgen.py` and regenerating.

SMA and WMA are the exceptions to calling TA-Lib once per series. Their running
sums keep the rounding error of prices that have left the window: up to 4e-5
relative on `extreme`. So `refgen.py` calls TA-Lib on each window alone.
