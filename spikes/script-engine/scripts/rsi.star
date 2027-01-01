N = 14

def init():
    return {"gain": 0.0, "loss": 0.0}

def step(s):
    n = len(close)
    if n == 1:
        return (nan,)
    d = close[0] - close[1]
    g = d if d > 0 else 0.0
    l = -d if d < 0 else 0.0
    if n <= N + 1:
        s["gain"] += g / N
        s["loss"] += l / N
        if n < N + 1:
            return (nan,)
    else:
        s["gain"] = (s["gain"] * (N - 1) + g) / N
        s["loss"] = (s["loss"] * (N - 1) + l) / N
    t = s["gain"] + s["loss"]
    if t == 0:
        return (0.0,)
    return (100 * s["gain"] / t,)
