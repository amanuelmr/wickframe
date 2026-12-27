# SPDX-License-Identifier: AGPL-3.0-only

"""Computes the expected outputs of the indicators whose reference is their
documented formula rather than TA-Lib, which the Go tests call directly.

Reads every datasets/<name>.csv and writes expected/<indicator>/<name>.csv: one
column per case, headed "<params as a query string>/<output id>", one row per
dataset bar, empty where the reference has no value. Nothing here uses
Wickframe's own code.
"""

import csv
import math
import pathlib
import sys

import numpy as np
import talib

ROOT = pathlib.Path(__file__).resolve().parents[2] / "testdata" / "indicators"


def ichimoku(p, bars, t=None):
    # Not in TA-Lib: the middle of each window's range, taken from the window
    # directly; every output at the bar it is computed at, unshifted.
    _, h, l, c, _ = bars

    def mid(n):
        out = np.full(len(c), np.nan)
        for i in range(n - 1, len(c)):
            out[i] = (h[i - n + 1 : i + 1].max() + l[i - n + 1 : i + 1].min()) / 2
        return out

    conversion, base = mid(p["conversion"]), mid(p["base"])
    return {"conversion": conversion, "base": base, "spanA": (conversion + base) / 2,
            "spanB": mid(p["spanB"]), "lagging": c.copy()}


def mfi(p, bars, t=None):
    # The formula, each window summed exactly, with 50 for a window with no
    # flow either way.
    _, h, l, c, v = bars
    tp, n = talib.TYPPRICE(h, l, c), p["length"]
    flow = money_flow(bars)
    out = np.full(len(tp), np.nan)
    for i in range(n, len(tp)):
        w = flow[i - n + 1 : i + 1]
        pos, neg = math.fsum(f for f in w if f > 0), math.fsum(-f for f in w if f < 0)
        out[i] = 100 * pos / (pos + neg) if pos + neg > 0 else 50
    return {"mfi": out}


def money_flow(bars):
    _, h, l, c, v = bars
    tp = talib.TYPPRICE(h, l, c)
    return [0.0] + [tp[i] * v[i] * np.sign(tp[i] - tp[i - 1]) for i in range(1, len(tp))]


def check_mfi(p, bars, out):
    """Asserts that MFI equals TA-Lib's wherever the window's flow is at least
    1; under that, TA-Lib gives 0."""
    _, h, l, c, v = bars
    n, flow = p["length"], money_flow(bars)
    ref = talib.MFI(h, l, c, v, timeperiod=n)
    for i in range(n, len(out)):
        if math.fsum(abs(f) for f in flow[i - n + 1 : i + 1]) >= 1:
            assert abs(out[i] - ref[i]) <= 1e-9 * max(1, abs(ref[i])), (i, out[i], ref[i])


# Each indicator's cases: its function and the params of each case, as the
# indicator's descriptor names them.
CASES = {
    "ichimoku": (ichimoku, [
        {"conversion": 1, "base": 2, "spanB": 3, "displacement": 1},
        {"conversion": 9, "base": 26, "spanB": 52, "displacement": 26},
        {"conversion": 100, "base": 20, "spanB": 200, "displacement": 30},
    ]),
    "mfi": (mfi, [
        {"length": 2},
        {"length": 14},
        {"length": 200},
    ]),
}


def read(path):
    """The bars' open, high, low, close and volume, and their open times."""
    with path.open(newline="") as f:
        rows = list(csv.DictReader(f))
    bars = tuple(np.array([float(r[k]) for r in rows]) for k in "ohlcv")
    return bars, np.array([int(r["t"]) for r in rows])


def cell(x):
    return "" if math.isnan(x) else repr(float(x))


def main():
    talib.set_unstable_period("ALL", 0)
    header = (
        "# The documented formula, written out in tools/refgen/refgen.py "
        "(source averages from TA-Lib); no Wickframe code"
    )
    for path in sorted((ROOT / "datasets").glob("*.csv")):
        bars, t = read(path)
        for ind, (fn, cases) in CASES.items():
            cols, names = [], []
            for p in cases:
                query = "&".join(f"{k}={v}" for k, v in p.items())
                for out, values in fn(p, bars, t).items():
                    names.append(f"{query}/{out}")
                    cols.append(values)
                # TA-Lib's running sums lose up to 2.8e-2 relative on the
                # extreme dataset's prices, from 1e-6 to 1e12.
                if ind == "mfi" and path.stem != "extreme":
                    check_mfi(p, bars, values)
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
