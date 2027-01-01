indicator(title = "SMA")
length = param("length", 9, min = 1, max = 1000)
plot("sma")

def init():
    return {}

def step(s):
    if len(close) < length:
        return nan
    total = 0.0
    for i in range(length):
        total += close[length - 1 - i]
    return total / length
