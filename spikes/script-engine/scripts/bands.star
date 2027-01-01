# Bollinger Bands written the way a user would: loops over the window each bar.
N = 20

def init():
    return {}

def step(s):
    if len(close) < N:
        return (nan, nan, nan)
    total = 0.0
    for i in range(N):
        total += close[i]
    mean = total / N
    sq = 0.0
    for i in range(N):
        sq += (close[i] - mean) * (close[i] - mean)
    sd = math.sqrt(sq / N)
    return (mean, mean + 2 * sd, mean - 2 * sd)
