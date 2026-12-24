#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only

# Creates the secrets docker-compose.yml reads, keeping any that exist. Compose
# mounts them as they are on the host, so the files are readable by the
# containers' users and the directory keeps other users out.
set -euo pipefail
cd "$(dirname "$0")"

mkdir -p secrets
chmod 700 secrets
if [ ! -f secrets/pg_password ]; then
  openssl rand -hex 24 >secrets/pg_password
fi
if [ ! -f secrets/pg_dsn ]; then
  printf 'postgres://wickframe:%s@db:5432/wickframe?sslmode=disable\n' "$(cat secrets/pg_password)" >secrets/pg_dsn
fi
if [ ! -f secrets/wickframe.key ]; then
  openssl rand -base64 32 >secrets/wickframe.key
fi
chmod 644 secrets/*
echo "secrets are in $(pwd)/secrets: back up wickframe.key, which seals data source credentials"
