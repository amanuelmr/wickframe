indicator(title = "EMA")
length = param("length", 9, min = 1, max = 1000)
plot("ema")

def init():
    return {"n": 0, "sum": 0.0, "ema": nan}

def step(s):
    s["n"] += 1
    if s["n"] < length:
        s["sum"] += close[0]
        return nan
    if s["n"] == length:
        s["ema"] = (s["sum"] + close[0]) / length
    else:
        s["ema"] += 2.0 / (length + 1) * (close[0] - s["ema"])
    return s["ema"]
