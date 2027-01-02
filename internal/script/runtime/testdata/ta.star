indicator(title = "EMA cross", pane = "separate")
fast = param("fast", 12, min = 1, max = 500)
slow = param("slow", 26, min = 1, max = 500)
src = param("source", close)
plot("diff", kind = "histogram")
plot("fast")
f = ta.ema(src, length = fast)
s = ta.ema(src, length = slow)
upper, middle, lower = ta.bbands(close, length = 20)

def init():
    return {"crosses": 0, "last": []}

def step(st):
    if isnan(s[0]) or isnan(s[1]):
        return (nan, f[0])
    if (f[0] > s[0]) != (f[1] > s[1]):
        st["crosses"] += 1
    st["last"].append(middle[0])
    if len(st["last"]) > 5:
        st["last"].pop(0)
    return (f[0] - s[0], f[0])
