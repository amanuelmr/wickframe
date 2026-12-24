# Install

Each tagged release from v0.1 publishes signed archives on
[GitHub Releases](https://github.com/amanuelmr/wickframe/releases) and a signed
image, `ghcr.io/amanuelmr/wickframe`. There is no release yet; until then, build
from source ([Quick start](../../README.md#quick-start)). Every way opens on a live Binance chart
at <http://127.0.0.1:7317> with no config file. Where Binance is not available,
add `--sources kraken` (or `-e WICKFRAME_SOURCES=kraken`) on the first start.

## Binary

```bash
VERSION=0.1.0 OS=linux ARCH=amd64   # or darwin/arm64, windows/amd64, ...
base=https://github.com/amanuelmr/wickframe/releases/download/v$VERSION
curl -fLO "$base/wickframe_${VERSION}_${OS}_${ARCH}.tar.gz" \
     -fLO "$base/checksums.txt" -fLO "$base/checksums.txt.sigstore.json"

# The checksums were signed by this repository's release workflow, and the
# archive matches them and was built by it.
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/amanuelmr/wickframe/.github/workflows/release.yml@refs/tags/v$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt
gh attestation verify "wickframe_${VERSION}_${OS}_${ARCH}.tar.gz" --repo amanuelmr/wickframe

tar xzf "wickframe_${VERSION}_${OS}_${ARCH}.tar.gz" && ./wickframe serve
```

## Docker

```bash
docker run -d --name wickframe --restart unless-stopped \
  -p 127.0.0.1:7317:7317 -v wickframe-data:/data \
  -e WICKFRAME_SERVER_ALLOW_REMOTE=true \
  --read-only --tmpfs /tmp --stop-timeout 40 \
  ghcr.io/amanuelmr/wickframe:0.1
docker inspect -f '{{.State.Health.Status}}' wickframe   # healthy

cosign verify ghcr.io/amanuelmr/wickframe:0.1 \
  --certificate-identity-regexp '^https://github.com/amanuelmr/wickframe/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/amanuelmr/wickframe:0.1 --repo amanuelmr/wickframe
```

Wickframe has no sign-in yet, so it refuses to listen anywhere but loopback. In a
container that rule cannot hold, as a published port reaches the container only
off its loopback; `WICKFRAME_SERVER_ALLOW_REMOTE=true` lifts it, with a warning at
every start. Publish the port on the host's loopback only, as above, and put a
reverse proxy that authenticates in front to reach it from elsewhere
([security](../architecture/11-security.md) T1). Back up the `wickframe-data`
volume: it holds the database and the key that seals data source credentials.

## Docker Compose

[`deploy/compose`](../../deploy/compose) has Wickframe with PostgreSQL 18 in server mode,
and Wickframe alone with SQLite:

```bash
cd deploy/compose
./init-secrets.sh && docker compose up -d               # with PostgreSQL
docker compose -f docker-compose.sqlite.yml up -d       # or with SQLite
docker compose ps                                       # wickframe is healthy
curl -fsS http://127.0.0.1:7317/readyz                  # {"status":"ready"}
```

Pin the image by digest in production: see
[Deployment](../architecture/13-deployment.md#4-reference-docker-compose-server-mode).

## First start

Wickframe needs no configuration file. On the first start it creates its data
directory, the database in it, and the sources named by `--sources` (default
`binance`); after that, sources are managed in the app ([data sources](data-sources.md)).
In personal mode, with no secret key configured, it also generates
`secret.key` in the data directory and logs once that it should be backed up:
it seals the credentials of data sources, which cannot be read without it.
Every setting is in the [configuration reference](configuration.md).

## Upgrading

Back up first, then replace the binary or the image and start it. Migrations run
at start, under a lock, and `/readyz` answers ready once they are done. Any
version can move to the next minor version directly ([deployment §5](../architecture/13-deployment.md#5-upgrades)).

`wickframe backup` is planned ([storage §5](../architecture/08-storage.md#5-backup-and-restore-fr-ops-04)).
Until it lands, back up by hand:

- **SQLite:** stop Wickframe, then copy the whole data directory (or the
  `wickframe-data` volume). It holds the database and `secret.key`.
- **PostgreSQL:** `pg_dump --format=custom` the database, and keep a copy of the
  secret key file (`secrets/wickframe.key` with the Compose file).

## Rolling back

Restore the previous version's binary or image together with the backup taken
before the upgrade. A version refuses to start on a schema newer than its own, so
the previous version does not start on a database the newer one migrated
([storage §3](../architecture/08-storage.md#3-migrations)).
