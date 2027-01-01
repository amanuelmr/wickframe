function init() {
  return { h: [] };
}

function step(s) {
  s.h.push("x".repeat(1e6));
  return [0];
}
