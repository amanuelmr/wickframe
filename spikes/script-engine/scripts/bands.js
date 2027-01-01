// Bollinger Bands written the way a user would: loops over the window each bar.
const N = 20;

function init() {
  return {};
}

function step(s) {
  if (close.length < N) return [nan, nan, nan];
  let total = 0;
  for (let i = 0; i < N; i++) total += close[i];
  const mean = total / N;
  let sq = 0;
  for (let i = 0; i < N; i++) sq += (close[i] - mean) * (close[i] - mean);
  const sd = Math.sqrt(sq / N);
  return [mean, mean + 2 * sd, mean - 2 * sd];
}
