function f(n) {
  return f(n + 1) + 1;
}

function init() {
  return {};
}

function step(s) {
  f(0);
}
