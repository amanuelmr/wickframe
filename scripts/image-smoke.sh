#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only

# Runs the image named by $1 as the docs say and checks it: it runs in server
# mode, refusing to start without a secret key, and personal mode refuses to
# listen off loopback; with a key it turns healthy read-only with a named
# volume, logs a setup token, answers /readyz on the published port and refuses
# the API until sign-in, writes its data to /data and stops cleanly. Uses the
# fake source, so it needs no network.
set -euo pipefail

image=$1
name=wickframe-smoke
secrets=$(mktemp -d)
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker volume rm "$name" >/dev/null 2>&1 || true
  rm -rf "$secrets"
}
trap cleanup EXIT

refuses() {
  local want=$1
  shift
  if out=$(docker run --rm -e WICKFRAME_SOURCES=fake "$@" "$image" 2>&1); then
    echo "$out"
    echo "the image started" >&2
    exit 1
  fi
  echo "$out"
  grep -q "$want" <<<"$out"
}
echo "--- without a secret key"
refuses 'no secret key'
echo "--- in personal mode"
refuses 'want a loopback host:port' -e WICKFRAME_MODE=personal

echo "--- docker run with a secret key"
openssl rand -base64 32 >"$secrets/wickframe.key"
chmod 644 "$secrets/wickframe.key"
docker volume create "$name" >/dev/null
docker run -d --name "$name" --read-only --tmpfs /tmp -v "$name:/data" \
  -v "$secrets/wickframe.key:/run/secrets/wickframe.key:ro" \
  -e WICKFRAME_SECURITY_SECRET_KEY_FILE=/run/secrets/wickframe.key \
  -p 127.0.0.1:7317:7317 --health-interval 2s -e WICKFRAME_SOURCES=fake "$image"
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
logs=$(docker logs "$name" 2>&1)
grep -q 'enter the setup token' <<<"$logs"
echo "setup token logged"
code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:7317/api/v1/layouts)
echo "GET /api/v1/layouts signed out: $code"
[ "$code" = 401 ]

echo "--- /data"
# Listed once into a variable: grep -q quitting early would fail tar on a closed pipe.
files=$(docker cp "$name:/data" - | tar -tv)
echo "$files"
grep -q ' data/wickframe.db$' <<<"$files"
if grep -q ' data/secret.key$' <<<"$files"; then
  echo "server mode generated a secret key into /data" >&2
  exit 1
fi

echo "--- stop"
docker stop "$name" >/dev/null
echo "exit code $(docker inspect -f '{{.State.ExitCode}}' "$name")"
docker logs "$name" 2>&1 | tail -n 5
[ "$(docker inspect -f '{{.State.ExitCode}}' "$name")" = 0 ]
