# Bollinger Bands the way a user would write them: loops over the window.
indicator(title = "Bollinger Bands")
length = param("length", 20, min = 1, max = 1000)
mult = param("mult", 2.0, min = 0.1, max = 10.0)
plot("upper")
plot("middle")
plot("lower")

def init():
    return {}

def step(s):
    if len(close) < length:
        return (nan, nan, nan)
    total = 0.0
    for i in range(length):
        total += close[i]
    mean = total / length
    sq = 0.0
    for i in range(length):
        sq += (close[i] - mean) * (close[i] - mean)
    sd = math.sqrt(sq / length)
    return (mean + mult * sd, mean, mean - mult * sd)
