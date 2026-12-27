# refgen

Generates the indicator reference fixtures in `testdata/indicators/`
(06-indicators §6). This runs offline: the output is committed, and CI needs
no Python. For every indicator TA-Lib covers, the tests in
`internal/indicator/talib_test.go` call the official pure-Go TA-Lib
(`ta-lib.github.io/go`, BSD-3-Clause, a test-only dependency) directly, so
those have no expected-output files.

| Step | Writes |
|---|---|
| `datagen` (Go) | `datasets/<name>.csv`: 5,000 one-minute bars per dataset, `t,o,h,l,c,v`, seeded random walks with no real market data |
| `refgen.py` (Python) | `expected/<indicator>/<dataset>.csv` for Ichimoku and MFI: what their documented formula gives |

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

`requirements.txt` pins ta-lib-python (BSD-2-Clause, bundling the BSD-3-Clause
C library), used only for MFI's typical price and its check against TA-Lib
`MFI`, and numpy.

`datagen` uses `math/rand/v2`, whose streams may change between Go releases, so
regenerate the datasets only when you mean to change them, then rerun
`refgen.py`.

Ichimoku and MFI keep formula fixtures because TA-Lib's functions follow other
conventions: `ICHIMOKU` starts every line at the longest window and takes no
window under 2, and `MFI` gives 0 for a window whose flow is under 1, where
Wickframe gives 50. Their expected values come from the formula on their page
in `internal/indicator/docs/`, written out plainly in Python with exactly
rounded sums (`math.fsum`).

## Expected-output format

One column per case, headed `<params as a query string>/<output id>`, for
example `conversion=9&base=26&spanB=52&displacement=26/base`. There is one row
per dataset bar, and a cell is empty where the reference gives no value. The Go
tests build each case through the registry. Adding an indicator TA-Lib covers
means adding its cases to `talibRefs` in `internal/indicator/talib_test.go`;
otherwise add them to `CASES` in `refgen.py` and regenerate.
