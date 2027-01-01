N = 20

def init():
    return {"sum": 0.0}

def step(s):
    s["sum"] += close[0]
    if len(close) > N:
        s["sum"] -= close[N]
    if len(close) < N:
        return (nan,)
    return (s["sum"] / N,)
