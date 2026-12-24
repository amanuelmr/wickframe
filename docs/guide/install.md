# Install

Each tagged release from v0.1 publishes signed archives on
[GitHub Releases](https://github.com/amanuelmr/wickframe/releases) and a signed
image, `ghcr.io/amanuelmr/wickframe`; to build from source instead, see the
[Quick start](../../README.md#quick-start). Every way opens on a live Binance chart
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
# The key that seals data source credentials: keep it, and back it up.
mkdir -p wickframe && openssl rand -base64 32 >wickframe/secret.key
chmod 700 wickframe && chmod 644 wickframe/secret.key   # readable by the container's user
docker run -d --name wickframe --restart unless-stopped \
  -p 127.0.0.1:7317:7317 -v wickframe-data:/data \
  -v "$PWD/wickframe/secret.key:/run/secrets/wickframe.key:ro" \
  -e WICKFRAME_SECURITY_SECRET_KEY_FILE=/run/secrets/wickframe.key \
  --read-only --tmpfs /tmp --stop-timeout 40 \
  ghcr.io/amanuelmr/wickframe:0.2
docker inspect -f '{{.State.Health.Status}}' wickframe   # healthy
docker logs wickframe 2>&1 | grep 'setup token'          # for the first start, below

cosign verify ghcr.io/amanuelmr/wickframe:0.2 \
  --certificate-identity-regexp '^https://github.com/amanuelmr/wickframe/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/amanuelmr/wickframe:0.2 --repo amanuelmr/wickframe
```

The image runs in server mode, which requires sign-in, as a published port
reaches the container only off its loopback, where personal mode refuses to
listen ([security](../architecture/11-security.md) T1). Server mode also requires
the secret key above. The session cookie is `Secure`, so a browser keeps it only
over https or on a loopback address such as `127.0.0.1`: publish the port on the
host's loopback, as above, and to reach Wickframe from elsewhere, put a reverse
proxy that terminates TLS in front and set `WICKFRAME_SERVER_PUBLIC_URL` to its URL
([deployment §4.1](../architecture/13-deployment.md#41-reverse-proxy)), and set
`WICKFRAME_SERVER_TRUSTED_PROXIES` to the proxy's address as a CIDR, such as
`172.16.0.0/12` for Docker's networks, so each client has its own sign-in limit.
Back up the `wickframe-data` volume and the key.

## Docker Compose

[`deploy/compose`](../../deploy/compose) has Wickframe with PostgreSQL 18 in server mode,
and Wickframe alone with SQLite:

```bash
cd deploy/compose
./init-secrets.sh                                       # the secret key, and PostgreSQL's
docker compose up -d                                    # with PostgreSQL
docker compose -f docker-compose.sqlite.yml up -d       # or with SQLite
docker compose ps                                       # wickframe is healthy
curl -fsS http://127.0.0.1:7317/readyz                  # {"status":"ready"}
docker compose logs wickframe | grep 'setup token'      # for the first start, below
```

Pin the image by digest in production: see
[Deployment](../architecture/13-deployment.md#4-reference-docker-compose-server-mode).

## First start

Wickframe needs no configuration file. On the first start it creates its data
directory, the database in it, and the sources named by `--sources` (default
`binance`); after that, sources are managed in the app ([data sources](data-sources.md)).
Every setting is in the [configuration reference](configuration.md).

- **Personal mode** (the binary's default) has no accounts and listens only on
  loopback. With no secret key configured, it generates `secret.key` in the data
  directory and logs once that it should be backed up: it seals the credentials
  of data sources, which cannot be read without it.
- **Server mode** (`WICKFRAME_MODE=server`, the image's default) requires
  sign-in. There is no default password: until an
  admin exists, the server logs a one-time setup token at every start. Open
  `/setup`, for example <http://127.0.0.1:7317/setup>, and enter the token with
  the admin's username and a password of 12 to 128 characters. The admin takes
  over everything made in personal mode on the same database, and adds other
  users and admins under **Settings → Users**.

## Locked out

An admin who has lost their password, or every admin, gets back in from the host,
with the same configuration as the server, such as the same `WICKFRAME_*`
variables or `--config`. Each command asks for the password twice, or reads one
line from stdin, and never takes it as an argument:

```bash
wickframe user reset-password root        # a new password; ends root's sessions
wickframe user create --admin rescue      # another admin
# In a container:
docker exec -it wickframe /wickframe user reset-password root
docker compose exec wickframe /wickframe user reset-password root
```

`reset-password` also clears the account's lock after failed sign-ins. With no
admin yet, `create --admin` makes the first one, as setup does.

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

### From v0.1

- `server.allowRemote` (`WICKFRAME_SERVER_ALLOW_REMOTE`) is gone, and setting it
  stops the server with an unknown-key error: remove it. A container now runs in
  server mode, which listens off loopback because it requires sign-in.
- The image, and both Compose files, now run in server mode, which requires a
  secret key. With Compose, run `./init-secrets.sh` again: it keeps existing
  secrets and adds the key. With `docker run`, supply a key as above. A v0.1
  container in personal mode kept its key in the volume, at `/data/secret.key`:
  to keep the data source credentials it sealed, use that file as the key, for
  example `docker cp wickframe:/data/secret.key wickframe/secret.key`.
- Then sign in: the first start logs a setup token for the first admin, who
  keeps the layouts, drawings and watchlists made in v0.1.

## Rolling back

Restore the previous version's binary or image together with the backup taken
before the upgrade. A version refuses to start on a schema newer than its own, so
the previous version does not start on a database the newer one migrated
([storage §3](../architecture/08-storage.md#3-migrations)).
