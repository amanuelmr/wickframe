const N = 14;

function init() {
  return { gain: 0, loss: 0 };
}

function step(s) {
  const n = close.length;
  if (n === 1) return [nan];
  const d = close[0] - close[1];
  const g = d > 0 ? d : 0;
  const l = d < 0 ? -d : 0;
  if (n <= N + 1) {
    s.gain += g / N;
    s.loss += l / N;
    if (n < N + 1) return [nan];
  } else {
    s.gain = (s.gain * (N - 1) + g) / N;
    s.loss = (s.loss * (N - 1) + l) / N;
  }
  const t = s.gain + s.loss;
  if (t === 0) return [0];
  return [(100 * s.gain) / t];
}
