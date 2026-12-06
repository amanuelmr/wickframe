# SPDX-License-Identifier: AGPL-3.0-only

"""Computes the expected indicator outputs for testdata/indicators with TA-Lib.

Reads every datasets/<name>.csv and writes expected/<indicator>/<name>.csv: one
column per case, headed "<params as a query string>/<output id>", one row per
dataset bar, empty where TA-Lib has no value. Nothing here uses Wickframe's
own code.
"""

import csv
import math
import pathlib
import sys

import numpy as np
import talib

ROOT = pathlib.Path(__file__).resolve().parents[2] / "testdata" / "indicators"


def source(name, o, h, l, c):
    """The source price, computed with TA-Lib where it is an average."""
    return {
        "close": c,
        "open": o,
        "high": h,
        "low": l,
        "hl2": talib.MEDPRICE(h, l),
        "hlc3": talib.TYPPRICE(h, l, c),
        "ohlc4": talib.AVGPRICE(o, h, l, c),
    }[name]


def per_window(fn, x, n, **kw):
    """fn's last value for each window of n values, computed on that window
    alone, so no running total carries error from values that have left it."""
    out = np.full(len(x), np.nan)
    for i in range(n - 1, len(x)):
        out[i] = fn(x[i - n + 1 : i + 1], timeperiod=n, **kw)[-1]
    return out


def sma(p, bars):
    # TA-Lib's running total keeps the rounding error of every price that has
    # left the window, up to 4e-5 relative on the extreme dataset.
    return {"sma": per_window(talib.SMA, source(p["source"], *bars), p["length"])}


def wma(p, bars):
    # TA-Lib's running sums drift like SMA's.
    return {"wma": per_window(talib.WMA, source(p["source"], *bars), p["length"])}


def ema(p, bars):
    return {"ema": talib.EMA(source(p["source"], *bars), timeperiod=p["length"])}


def rsi(p, bars):
    return {"rsi": talib.RSI(source(p["source"], *bars), timeperiod=p["length"])}


# Each indicator's cases: its function and the params of each case, as the
# indicator's descriptor names them.
CASES = {
    "sma": (sma, [
        {"length": 1, "source": "close"},
        {"length": 20, "source": "close"},
        {"length": 200, "source": "hlc3"},
    ]),
    "ema": (ema, [
        {"length": 2, "source": "close"},
        {"length": 20, "source": "ohlc4"},
        {"length": 200, "source": "close"},
    ]),
    "rsi": (rsi, [
        {"length": 2, "source": "close"},
        {"length": 14, "source": "close"},
        {"length": 100, "source": "hl2"},
    ]),
    "wma": (wma, [
        {"length": 1, "source": "close"},
        {"length": 20, "source": "close"},
        {"length": 200, "source": "hlc3"},
    ]),
}


def read(path):
    with path.open(newline="") as f:
        rows = list(csv.DictReader(f))
    return tuple(np.array([float(r[k]) for r in rows]) for k in "ohlc")


def cell(x):
    return "" if math.isnan(x) else repr(float(x))


def main():
    talib.set_unstable_period("ALL", 0)
    header = (
        f"# TA-Lib {talib.__ta_version__.decode().split()[0]} through "
        f"ta-lib-python {talib.__version__}, unstable periods 0; "
        "written by tools/refgen/refgen.py"
    )
    for path in sorted((ROOT / "datasets").glob("*.csv")):
        bars = read(path)
        for ind, (fn, cases) in CASES.items():
            cols, names = [], []
            for p in cases:
                query = "&".join(f"{k}={v}" for k, v in p.items())
                for out, values in fn(p, bars).items():
                    names.append(f"{query}/{out}")
                    cols.append(values)
            dest = ROOT / "expected" / ind / path.name
            dest.parent.mkdir(parents=True, exist_ok=True)
            with dest.open("w", newline="") as f:
                f.write(header + "\n")
                w = csv.writer(f, lineterminator="\n")
                w.writerow(names)
                for row in zip(*cols):
                    w.writerow([cell(x) for x in row])
    return 0


if __name__ == "__main__":
    sys.exit(main())
