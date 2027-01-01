indicator(title = "RSI", pane = "separate")
length = param("length", 14, min = 1, max = 1000)
plot("rsi")

def init():
    return {"n": 0, "gain": 0.0, "loss": 0.0}

def step(s):
    s["n"] += 1
    if s["n"] == 1:
        return nan
    d = close[0] - close[1]
    g = d if d > 0 else 0.0
    l = -d if d < 0 else 0.0
    if s["n"] <= length + 1:
        s["gain"] += g
        s["loss"] += l
        if s["n"] < length + 1:
            return nan
        s["gain"] /= length
        s["loss"] /= length
    else:
        s["gain"] = (s["gain"] * (length - 1) + g) / length
        s["loss"] = (s["loss"] * (length - 1) + l) / length
    t = s["gain"] + s["loss"]
    if t == 0:
        return 50.0
    return 100 * s["gain"] / t
