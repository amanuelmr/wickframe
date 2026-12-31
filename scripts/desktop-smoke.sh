#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only

# Launches the desktop app in $1 with a fresh data directory and the fake
# source, and checks that its server becomes ready and admits only the
# window, that the window loads a chart (a WebSocket subscription), and that
# `--quit` stops it cleanly within the 30 s shutdown budget (NFR-REL-04).
set -euo pipefail

app=$1
dir=$(mktemp -d)
# Git Bash on Windows: a path the app itself can open.
command -v cygpath >/dev/null && dir=$(cygpath -m "$dir")
log=$dir/log
export WICKFRAME_DATA_DIR=$dir/data WICKFRAME_SOURCES=fake WICKFRAME_LOG_FORMAT=text
"$app" 2>"$log" &
pid=$!
trap 'cat "$log"; kill "$pid" 2>/dev/null || true' EXIT

wait_for() { # seconds, description, command...
  local n=$1 what=$2
  shift 2
  for _ in $(seq "$n"); do
    "$@" >/dev/null 2>&1 && return 0
    kill -0 "$pid" 2>/dev/null || { echo "the app exited while waiting for $what" >&2; return 1; }
    sleep 1
  done
  echo "no $what in ${n}s" >&2
  return 1
}

wait_for 60 "server" grep -q 'msg=serving' "$log"
url=$(sed -n 's/.*msg=serving url=\([^ ]*\).*/\1/p' "$log" | head -1)
wait_for 30 "/readyz" curl -fsS "$url/readyz"
[[ $(curl -s -o /dev/null -w '%{http_code}' "$url/api/v1/layouts") == 403 ]] ||
  { echo "the server admitted a request without the window's cookie" >&2; exit 1; }
subscribed() { curl -fsS "$url/metrics" | grep -Eq '^wickframe_ws_subscriptions [1-9]'; }
wait_for 90 "chart subscription from the window" subscribed

start=$SECONDS
"$app" --quit
wait "$pid" || { echo "the app exited with $?" >&2; exit 1; }
trap 'cat "$log"' EXIT
(( SECONDS - start <= 35 )) || { echo "quitting took $((SECONDS - start))s" >&2; exit 1; }
grep -q 'msg=stopped' "$log" || { echo "the server did not stop cleanly" >&2; exit 1; }
echo "desktop smoke test passed in $SECONDS s"
