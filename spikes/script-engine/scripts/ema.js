const N = 20;
const K = 2 / (N + 1);

function init() {
  return { sum: 0, ema: nan };
}

function step(s) {
  const n = close.length;
  if (n < N) {
    s.sum += close[0];
    return [nan];
  }
  if (n === N) s.ema = (s.sum + close[0]) / N;
  else s.ema += K * (close[0] - s.ema);
  return [s.ema];
}
