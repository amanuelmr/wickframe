const N = 20;

function init() {
  return { sum: 0 };
}

function step(s) {
  s.sum += close[0];
  if (close.length > N) s.sum -= close[N];
  if (close.length < N) return [nan];
  return [s.sum / N];
}
