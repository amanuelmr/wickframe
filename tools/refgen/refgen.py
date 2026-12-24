# SPDX-License-Identifier: AGPL-3.0-only

"""Computes the expected indicator outputs for testdata/indicators.

Reads every datasets/<name>.csv and writes expected/<indicator>/<name>.csv: one
column per case, headed "<params as a query string>/<output id>", one row per
dataset bar, empty where the reference has no value. The reference is TA-Lib
where it has the indicator, and otherwise the documented formula, written out
here. Nothing here uses Wickframe's own code.
"""

import csv
import math
import pathlib
import sys

import numpy as np
import talib

ROOT = pathlib.Path(__file__).resolve().parents[2] / "testdata" / "indicators"


def source(name, o, h, l, c, v):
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


def sma(p, bars, t=None):
    # TA-Lib's running total keeps the rounding error of every price that has
    # left the window, up to 4e-5 relative on the extreme dataset.
    return {"sma": per_window(talib.SMA, source(p["source"], *bars), p["length"])}


def wma(p, bars, t=None):
    # TA-Lib's running sums drift like SMA's.
    return {"wma": per_window(talib.WMA, source(p["source"], *bars), p["length"])}


def vwma(p, bars, t=None):
    # Not in TA-Lib: the sum of price times volume over the window, divided by
    # the window's volume, each sum exactly rounded.
    x, v, n = source(p["source"], *bars), bars[4], p["length"]
    out = np.full(len(x), np.nan)
    for i in range(n - 1, len(x)):
        w = slice(i - n + 1, i + 1)
        volume = math.fsum(v[w])
        if volume > 0:
            out[i] = math.fsum(x[w] * v[w]) / volume
    return {"vwma": out}


def plain_wma(x, n):
    """The weighted moving average of x over n values, newest weighted n,
    each window summed exactly; NaN until the first full window of numbers."""
    weights = np.arange(1, n + 1, dtype=float)
    out = np.full(len(x), np.nan)
    for i in range(n - 1, len(x)):
        w = x[i - n + 1 : i + 1]
        if not np.isnan(w).any():
            out[i] = math.fsum(weights * w) / (n * (n + 1) / 2)
    return out


def hma(p, bars, t=None):
    # Not in TA-Lib: WMA(2·WMA(x, n // 2) − WMA(x, n), round(√n)), with the
    # half length rounded down and the square root rounded half up.
    x, n = source(p["source"], *bars), p["length"]
    diff = 2 * plain_wma(x, n // 2) - plain_wma(x, n)
    return {"hma": plain_wma(diff, int(math.floor(math.sqrt(n) + 0.5)))}


def bbands(p, bars, t=None):
    # Per window, as TA-Lib's running sums drift like SMA's.
    x, n, k = source(p["source"], *bars), p["length"], p["mult"]
    bands = [np.full(len(x), np.nan) for _ in range(3)]
    for i in range(n - 1, len(x)):
        window = talib.BBANDS(x[i - n + 1 : i + 1], timeperiod=n, nbdevup=k, nbdevdn=k, matype=0)
        for band, values in zip(bands, window):
            band[i] = values[-1]
    return dict(zip(["upper", "middle", "lower"], bands))


def keltner(p, bars, t=None):
    # Not in TA-Lib: EMA(length) ± mult·ATR(atrLength), the EMA seeded with
    # the mean of its first length prices and the ATR with that of its first
    # atrLength true ranges, written out bar by bar.
    _, h, l, c, _ = bars
    x, n, m, k = source(p["source"], *bars), p["length"], p["atrLength"], p["mult"]
    middle = np.full(len(x), np.nan)
    for i in range(n - 1, len(x)):
        if i == n - 1:
            middle[i] = math.fsum(x[:n]) / n
        else:
            middle[i] = 2 / (n + 1) * x[i] + (1 - 2 / (n + 1)) * middle[i - 1]
    atr = np.full(len(x), np.nan)
    tr = [math.nan] + [max(h[i] - l[i], abs(h[i] - c[i - 1]), abs(l[i] - c[i - 1])) for i in range(1, len(x))]
    for i in range(m, len(x)):
        atr[i] = math.fsum(tr[1 : m + 1]) / m if i == m else (atr[i - 1] * (m - 1) + tr[i]) / m
    # The channel has values once both the EMA and the ATR do.
    middle[np.isnan(atr)] = np.nan
    return {"upper": middle + k * atr, "middle": middle, "lower": middle - k * atr}


def ema(p, bars, t=None):
    return {"ema": talib.EMA(source(p["source"], *bars), timeperiod=p["length"])}


def dema(p, bars, t=None):
    return {"dema": talib.DEMA(source(p["source"], *bars), timeperiod=p["length"])}


def tema(p, bars, t=None):
    return {"tema": talib.TEMA(source(p["source"], *bars), timeperiod=p["length"])}


def atr(p, bars, t=None):
    _, h, l, c, _ = bars
    return {"atr": talib.ATR(h, l, c, timeperiod=p["length"])}


def donchian(p, bars, t=None):
    _, h, l, _, _ = bars
    upper, lower = talib.MAX(h, timeperiod=p["length"]), talib.MIN(l, timeperiod=p["length"])
    return {"upper": upper, "middle": (upper + lower) / 2, "lower": lower}


def rsi(p, bars, t=None):
    return {"rsi": talib.RSI(source(p["source"], *bars), timeperiod=p["length"])}


def macd(p, bars, t=None):
    # The MACD line from two TA-Lib EMAs and the signal line as the TA-Lib EMA
    # of it from its first value, not TA-Lib's MACD, which seeds its fast EMA
    # later (see the formula page).
    x = source(p["source"], *bars)
    line = talib.EMA(x, timeperiod=p["fast"]) - talib.EMA(x, timeperiod=p["slow"])
    first = int(np.argmax(~np.isnan(line)))
    signal = np.full(len(x), np.nan)
    signal[first:] = talib.EMA(line[first:], timeperiod=p["signal"])
    return {"macd": line, "signal": signal, "histogram": line - signal}


def stoch(p, bars, t=None):
    # TA-Lib leaves %K empty until %D has a value, so %K comes from a run
    # with a %D smoothing of 1.
    _, h, l, c, _ = bars
    kw = dict(fastk_period=p["length"], slowk_period=p["smoothK"], slowk_matype=0, slowd_matype=0)
    k, _ = talib.STOCH(h, l, c, slowd_period=1, **kw)
    _, d = talib.STOCH(h, l, c, slowd_period=p["smoothD"], **kw)
    return {"k": k, "d": d}


def cci(p, bars, t=None):
    _, h, l, c, _ = bars
    return {"cci": talib.CCI(h, l, c, timeperiod=p["length"])}


def willr(p, bars, t=None):
    _, h, l, c, _ = bars
    return {"r": talib.WILLR(h, l, c, timeperiod=p["length"])}


def adx(p, bars, t=None):
    _, h, l, c, _ = bars
    n = p["length"]
    return {
        "adx": talib.ADX(h, l, c, timeperiod=n),
        "plusDI": talib.PLUS_DI(h, l, c, timeperiod=n),
        "minusDI": talib.MINUS_DI(h, l, c, timeperiod=n),
    }


def sar(p, bars, t=None):
    _, h, l, _, _ = bars
    return {"sar": talib.SAR(h, l, acceleration=p["acceleration"], maximum=p["maximum"])}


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


def volume(p, bars, t=None):
    v = bars[4]
    return {"volume": v.copy(), "ma": per_window(talib.SMA, v, p["length"])}


def periods(t, anchor):
    """Each bar's anchor period: its UTC day, ISO week or month."""
    days = t // 86_400_000
    if anchor == "session":
        return days
    if anchor == "week":
        return (days + 3) // 7  # 1970-01-01 was a Thursday
    return days.astype("datetime64[D]").astype("datetime64[M]").astype(int)


def obv(p, bars, t=None):
    # TA-Lib's OBV over each anchor period, less the period's first volume:
    # TA-Lib starts its total there, the anchored OBV at 0.
    _, _, _, c, v = bars
    per, out = periods(t, p["anchor"]), np.full(len(c), np.nan)
    for k in np.unique(per):
        i = np.flatnonzero(per == k)
        out[i] = talib.OBV(c[i], v[i]) - v[i[0]]
    return {"obv": out}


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


def vwap(p, bars, t=None):
    # Not in TA-Lib: from the first bar of each anchor period, the exact sum
    # of price times volume over the exact sum of volume.
    x, v = source(p["source"], *bars), bars[4]
    per, out = periods(t, p["anchor"]), np.full(len(x), np.nan)
    for k in np.unique(per):
        i = np.flatnonzero(per == k)
        for j in range(len(i)):
            w = i[: j + 1]
            vol = math.fsum(v[w])
            if vol > 0:
                out[i[j]] = math.fsum(x[w] * v[w]) / vol
    return {"vwap": out}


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
    "vwma": (vwma, [
        {"length": 1, "source": "close"},
        {"length": 20, "source": "close"},
        {"length": 200, "source": "hlc3"},
    ]),
    "dema": (dema, [
        {"length": 2, "source": "close"},
        {"length": 20, "source": "ohlc4"},
        {"length": 200, "source": "close"},
    ]),
    "tema": (tema, [
        {"length": 2, "source": "close"},
        {"length": 20, "source": "ohlc4"},
        {"length": 200, "source": "close"},
    ]),
    "hma": (hma, [
        {"length": 2, "source": "close"},
        {"length": 9, "source": "close"},
        {"length": 220, "source": "hlc3"},
    ]),
    "bbands": (bbands, [
        {"length": 2, "mult": 1, "source": "close"},
        {"length": 20, "mult": 2, "source": "close"},
        {"length": 200, "mult": 2.5, "source": "hlc3"},
    ]),
    "atr": (atr, [
        {"length": 1},
        {"length": 14},
        {"length": 100},
    ]),
    "keltner": (keltner, [
        {"length": 2, "atrLength": 14, "mult": 1, "source": "close"},
        {"length": 20, "atrLength": 10, "mult": 2, "source": "close"},
        {"length": 200, "atrLength": 50, "mult": 1.5, "source": "hlc3"},
    ]),
    "donchian": (donchian, [
        {"length": 2},
        {"length": 20},
        {"length": 200},
    ]),
    "macd": (macd, [
        {"fast": 2, "slow": 3, "signal": 2, "source": "close"},
        {"fast": 12, "slow": 26, "signal": 9, "source": "close"},
        {"fast": 50, "slow": 20, "signal": 30, "source": "hlc3"},
    ]),
    "stoch": (stoch, [
        {"length": 1, "smoothK": 1, "smoothD": 1},
        {"length": 14, "smoothK": 1, "smoothD": 3},
        {"length": 50, "smoothK": 3, "smoothD": 5},
    ]),
    "cci": (cci, [
        {"length": 2},
        {"length": 20},
        {"length": 200},
    ]),
    "willr": (willr, [
        {"length": 2},
        {"length": 14},
        {"length": 200},
    ]),
    "adx": (adx, [
        {"length": 2},
        {"length": 14},
        {"length": 100},
    ]),
    "sar": (sar, [
        {"acceleration": 0.02, "maximum": 0.2},
        {"acceleration": 0.01, "maximum": 0.1},
        {"acceleration": 0.3, "maximum": 0.2},
    ]),
    "ichimoku": (ichimoku, [
        {"conversion": 1, "base": 2, "spanB": 3, "displacement": 1},
        {"conversion": 9, "base": 26, "spanB": 52, "displacement": 26},
        {"conversion": 100, "base": 20, "spanB": 200, "displacement": 30},
    ]),
    "volume": (volume, [
        {"length": 1},
        {"length": 20},
        {"length": 200},
    ]),
    "obv": (obv, [
        {"anchor": "session"},
        {"anchor": "week"},
        {"anchor": "month"},
    ]),
    "mfi": (mfi, [
        {"length": 2},
        {"length": 14},
        {"length": 200},
    ]),
    "vwap": (vwap, [
        {"anchor": "session", "source": "hlc3"},
        {"anchor": "session", "source": "close"},
        {"anchor": "week", "source": "ohlc4"},
    ]),
}

# The indicators TA-Lib does not have, whose reference is their formula above.
FORMULAS = {"vwma", "hma", "keltner", "ichimoku", "mfi", "vwap"}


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
    talib_header = (
        f"# TA-Lib {talib.__ta_version__.decode().split()[0]} through "
        f"ta-lib-python {talib.__version__}, unstable periods 0; "
        "written by tools/refgen/refgen.py"
    )
    formula_header = (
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
                f.write((formula_header if ind in FORMULAS else talib_header) + "\n")
                w = csv.writer(f, lineterminator="\n")
                w.writerow(names)
                for row in zip(*cols):
                    w.writerow([cell(x) for x in row])
    return 0


if __name__ == "__main__":
    sys.exit(main())
