N = 20
K = 2.0 / (N + 1)

def init():
    return {"sum": 0.0, "ema": nan}

def step(s):
    n = len(close)
    if n < N:
        s["sum"] += close[0]
        return (nan,)
    if n == N:
        s["ema"] = (s["sum"] + close[0]) / N
    else:
        s["ema"] += K * (close[0] - s["ema"])
    return (s["ema"],)
