#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only

# Runs the image named by $1 as the docs say and checks it: it refuses to listen
# off loopback without server.allowRemote, turns healthy read-only with a named
# volume, answers /readyz on the published port, writes its data to /data and
# stops cleanly. Uses the fake source, so it needs no network.
set -euo pipefail

image=$1
name=wickframe-smoke
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker volume rm "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "--- without server.allowRemote"
if out=$(docker run --rm -e WICKFRAME_SOURCES=fake "$image" 2>&1); then
  echo "$out"
  echo "the image started without server.allowRemote" >&2
  exit 1
fi
echo "$out"
grep -q 'want a loopback host:port' <<<"$out"

echo "--- docker run with server.allowRemote"
docker volume create "$name" >/dev/null
docker run -d --name "$name" --read-only --tmpfs /tmp -v "$name:/data" \
  -p 127.0.0.1:7317:7317 --health-interval 2s \
  -e WICKFRAME_SERVER_ALLOW_REMOTE=true -e WICKFRAME_SOURCES=fake "$image"
for _ in $(seq 60); do
  status=$(docker inspect -f '{{.State.Health.Status}}' "$name")
  [ "$status" = healthy ] && break
  sleep 1
done
docker ps --filter "name=$name" --format '{{.Image}}  {{.Status}}  {{.Ports}}'
[ "$status" = healthy ] || { docker logs "$name"; exit 1; }
docker exec "$name" /wickframe healthcheck && echo "healthcheck exit 0"
curl -fsS -i http://127.0.0.1:7317/readyz
echo

echo "--- /data"
# Listed once into a variable: grep -q quitting early would fail tar on a closed pipe.
files=$(docker cp "$name:/data" - | tar -tv)
echo "$files"
grep -q ' data/secret.key$' <<<"$files"
grep -q ' data/wickframe.db$' <<<"$files"

echo "--- stop"
docker stop "$name" >/dev/null
echo "exit code $(docker inspect -f '{{.State.ExitCode}}' "$name")"
docker logs "$name" 2>&1 | tail -n 5
[ "$(docker inspect -f '{{.State.ExitCode}}' "$name")" = 0 ]
