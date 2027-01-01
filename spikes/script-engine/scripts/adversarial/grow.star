def init():
    return {"h": []}

def step(s):
    s["h"].append("x" * 1000000)
    return (0.0,)
