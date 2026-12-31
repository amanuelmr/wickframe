# 13 · Deployment, Configuration and Upgrades

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-OPS-01…07, NFR-UX-01, NFR-MAINT-03 |
| **Decisions** | [ADR-0003](../adr/0003-go-modular-monolith.md), [ADR-0009](../adr/0009-desktop-shell.md), [ADR-0015](../adr/0015-supply-chain-and-release.md) |

## 1. Distribution channels

All artifacts are distributed openly through GitHub (Releases and the GitHub
Container Registry) and the project website, which links to them. There is no app
store distribution ([vision](../product/vision.md#5-non-goals)).

| Channel | Artifact | Audience | Milestone |
|---|---|---|---|
| GitHub Releases | `wickframe_<ver>_<os>_<arch>.tar.gz/.zip` plus checksums, signatures, SBOMs | Everyone | M1 |
| Container registry | `ghcr.io/amanuelmr/wickframe:<ver>` (multi-arch, distroless, non-root) | Server and homelab | M1 |
| Docker Compose | `deploy/compose/docker-compose.yml` (Wickframe + PostgreSQL), plus a SQLite-only variant | Server and homelab | M1 |
| Desktop app | `wickframe-desktop_<ver>_<os>_<arch>` archives (Windows, macOS, Linux), unsigned, attached to GitHub Releases ([guide](../guide/desktop.md)) | P1 users | M3 |
| Helm chart | `deploy/helm/wickframe`, published as `oci://ghcr.io/amanuelmr/charts/wickframe` ([guide](../guide/kubernetes.md)) | Kubernetes users | M3 |
| Package managers | Homebrew tap, Scoop, AUR (community) | Convenience | Post-M3 |

## 2. Configuration

### 2.1 Sources and precedence

Precedence, highest first: **command-line flags → environment variables
(`WICKFRAME_…`) → config file (`wickframe.yaml`) → built-in defaults**. Loaded
with `knadh/koanf` v2; the CLI uses `spf13/cobra`.

* Environment mapping: `WICKFRAME_`, then the key in upper case with `_` for each
  dot and before each word of a camelCase name: `server.listen` ↔
  `WICKFRAME_SERVER_LISTEN`, `server.publicURL` ↔ `WICKFRAME_SERVER_PUBLIC_URL`.
  Lists are comma-separated.
* A `*_FILE` variant reads a secret from a file, for Docker and Kubernetes secrets:
  `WICKFRAME_DATABASE_POSTGRES_DSN_FILE`. The master key has its own key for this,
  `security.secretKeyFile` (`WICKFRAME_SECURITY_SECRET_KEY_FILE`).
* The config file is the one named by `--config` or `WICKFRAME_CONFIG`; there is
  none by default.
* Flags that predate the keys stay as aliases: `--addr` (`server.listen`),
  `--public-url` (`server.publicURL`), `--data-dir` (`dataDir`) and `--sources`
  (`sources`).
* `wickframe config validate` checks the configuration `serve` would use, and
  `wickframe config print --redacted` prints each key with its value and where it
  came from, showing only whether a secret is set.
* **Unknown keys are an error** (catches typos), from the file or as a
  `WICKFRAME_…` variable. Variables starting `WICKFRAME_TEST_` are reserved for
  tests and ignored. Every key has a documented default and validation, and an
  error names the key and where its value came from.

### 2.2 Key settings (initial)

Implemented today: `mode`, `server.listen`, `server.publicURL`,
`server.trustedProxies`, `server.shutdownDelay`, `server.admin.listen`, `dataDir`, `database.*`, `sources`,
`security.*`, `auth.session.*` and `log.*`. The rest are planned.

```yaml
mode: personal              # personal | server
server:
  listen: "127.0.0.1:7317"  # loopback only in personal mode, which has no sign-in (FR-USER-01)
  publicURL: ""             # the URL browsers use, such as behind a reverse proxy on this host; the only Host answered and Origin allowed
  shutdownDelay: 0s         # up to 15s: on SIGTERM /readyz answers 503 this long before the listener closes, so a load balancer stops first
  trustedProxies: []        # CIDRs of reverse proxies whose X-Forwarded-For names the client (the sign-in limit's)
  targets: ["all"]          # ADR-0003 roles
  admin:
    listen: ""              # e.g. "127.0.0.1:7318": then /metrics is served only there (pprof is planned)
database:
  driver: sqlite            # sqlite | postgres
  migrate: true             # false: refuse to start if the schema is not the binary's
  sqlite:
    path: ""                # default: <dataDir>/wickframe.db
  postgres:
    dsn: ""                 # or WICKFRAME_DATABASE_POSTGRES_DSN_FILE
dataDir: ""                 # default per OS: $XDG_DATA_HOME/wickframe (~/.local/share/wickframe),
                            # ~/Library/Application Support/Wickframe, %LocalAppData%\Wickframe
sources: ["binance"]        # connectors stored as data sources on the first start (§2.3)
security:
  secretKey: ""             # base64; or secretKeyFile. One is required in server mode (11 §5)
  secretKeyFile: ""
auth:                       # server mode, which always requires sign-in (ADR-0014)
  session:
    idleTimeout: 168h       # a session unused this long ends
    lifetime: 720h          # a session ends this long after sign-in, used or not
  oidc: {}                  # issuer, clientID, clientSecretFile, scopes, roleClaim…
log:
  level: info
  format: auto
telemetry:
  otlp:
    endpoint: ""            # empty = tracing off
storage:
  retention: { "1m": "365d", "3m": "365d", "5m": "5y", "15m": "5y", "30m": "5y" }
  timescale: { enabled: auto }
features: {}                # feature flags, all default off
```

The full reference, generated from the keys by `wickframe config docs`, is the
[configuration reference](../guide/configuration.md).

### 2.3 Data sources and the secret key

Data sources are stored in the database (`data_sources`) and configured in the app
or through `/api/v1/sources`; enabling, disabling or changing one needs no restart.
`--sources` (default `binance`, which needs no account, so a new install opens
on a live chart without a config file; NFR-UX-01) only seeds them: on a start with no data sources
stored, one is stored per listed connector, with the connector's ID as its slug.
On any later start the stored sources are the configuration, and a `--sources`
given on the command line is ignored with a warning. Use `--sources fake` for
the offline demo market, and another source where Binance is not available (it
blocks some countries, the US among them).

If Binance cannot be reached on the first start, the server still starts, and
Settings → Sources shows it as an error, with the catalogue error and when it
retries: the server syncs the catalogue again with backoff (from 30 s up to every
30 minutes) until it succeeds, or at once when the source is turned off and on.
The first layout and watchlist still open its BTC and
ETH dollar pairs (`binance:BTCUSDT`, `binance:ETHUSDT`), which show data once the
catalogue is in. Startup waits for the first sync (up to 30 s), so a browser
opened meanwhile gets 503 until it ends.

Their credentials are encrypted with the master key (11-security §5), read from
`security.secretKey` (`WICKFRAME_SECURITY_SECRET_KEY`, base64) or the file named by
`security.secretKeyFile` (`WICKFRAME_SECURITY_SECRET_KEY_FILE`).
With neither, personal mode generates one at `<data dir>/secret.key` (mode 0600) on
the first start and logs once that it should be backed up: without it, stored
credentials cannot be read, and those sources start in error until their
credentials are entered again.

## 3. Container image

* Base: `gcr.io/distroless/static-debian13:nonroot` (UID 65532). No shell.
* `ENTRYPOINT ["/wickframe"]`, `CMD ["serve"]`. Data directory: `/data` (a volume,
  owned by the nonroot user).
* Exposes 7317 and sets `WICKFRAME_SERVER_LISTEN=0.0.0.0:7317`, since inside the
  container's network namespace a published port cannot reach 127.0.0.1, and
  `WICKFRAME_MODE=server`, which requires sign-in and so may listen there
  (11-security T1). Server mode requires a secret key, so the image refuses to
  start until the operator supplies one, as a file with
  `WICKFRAME_SECURITY_SECRET_KEY_FILE`. The `Host` check answers only
  `127.0.0.1`, `localhost` and `[::1]` on port 7317 unless `server.publicURL` is
  set, so publish the same port number, or set the URL. The session cookie is
  `Secure`, so browsers keep it only over https or on a loopback address: reach
  the server from elsewhere through a reverse proxy that terminates TLS.
* Health check: `HEALTHCHECK` runs `/wickframe healthcheck`, a subcommand that loads
  the configuration as `serve` does and requests `/livez` on `server.listen` (there
  is no curl in distroless).
* Read-only root filesystem compatible; writes only to `/data` and `/tmp` (tmpfs).
* Built by GoReleaser for linux/amd64 and linux/arm64, with an SPDX SBOM
  attestation, a cosign signature and a build provenance attestation.
* Labels: OCI annotations (`org.opencontainers.image.*`), including the source,
  version and license.

## 4. Reference Docker Compose (server mode)

```yaml
services:
  wickframe:
    image: ghcr.io/amanuelmr/wickframe:0.1   # pin a digest in production
    restart: unless-stopped
    environment:
      WICKFRAME_SERVER_PUBLIC_URL: https://charts.example.com
      WICKFRAME_SERVER_SHUTDOWN_DELAY: 5s
      WICKFRAME_DATABASE_DRIVER: postgres
      WICKFRAME_DATABASE_POSTGRES_DSN_FILE: /run/secrets/pg_dsn
      WICKFRAME_SECURITY_SECRET_KEY_FILE: /run/secrets/wf_key
    secrets: [pg_dsn, wf_key]
    volumes: [wickframe-data:/data]
    ports: ["127.0.0.1:7317:7317"]          # put a TLS reverse proxy in front
    healthcheck:
      test: ["CMD", "/wickframe", "healthcheck"]
    stop_grace_period: 40s
    depends_on:
      db: { condition: service_healthy }
    read_only: true
    tmpfs: [/tmp]
    security_opt: ["no-new-privileges:true"]
    cap_drop: [ALL]
  db:
    image: postgres:18
    restart: unless-stopped
    environment:
      POSTGRES_DB: wickframe
      POSTGRES_USER: wickframe
      POSTGRES_PASSWORD_FILE: /run/secrets/pg_password
    secrets: [pg_password]
    volumes: [pg-data:/var/lib/postgresql]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U wickframe"]
      interval: 10s
secrets:
  pg_dsn: { file: ./secrets/pg_dsn }
  pg_password: { file: ./secrets/pg_password }
  wf_key: { file: ./secrets/wickframe.key }
volumes:
  wickframe-data: {}
  pg-data: {}
```

This is illustrative. The maintained files live in `deploy/compose/` and are
exercised by CI: `docker-compose.yml` (this one; `./init-secrets.sh` creates the
secrets) and `docker-compose.sqlite.yml` (Wickframe alone, with SQLite and the
key from the same script). Both run the image in server mode with the port
published on the host's loopback, `WICKFRAME_SERVER_SHUTDOWN_DELAY: 5s`, and
`stop_grace_period: 40s`, since Docker's default 10 s would kill the
server partway through its 30 s shutdown. Compose mounts the secret files as they
are on the host, so `init-secrets.sh` makes them readable by the containers'
users and the `secrets/` directory private; the server's warning that other
users can read the key file is expected there.

### 4.1 Reverse proxy

Wickframe answers only requests whose `Host` header is the host of
`--public-url` (DNS rebinding protection, [security](11-security.md) T4); any
other `Host` gets `421 Misdirected Request`. A reverse proxy in front must
therefore pass the browser's `Host` through. With nginx, which sends the
upstream's own address unless told otherwise:

```nginx
location / {
    proxy_pass http://127.0.0.1:7317;
    proxy_set_header Host $host;
    # The WebSocket at /api/v1/ws needs the upgrade headers too.
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
}
```

Caddy's `reverse_proxy` passes the `Host` header by default, so it needs no
extra setting.

Sign-in attempts are limited per client address. Behind a proxy every request
comes from the proxy's address, so set `server.trustedProxies` to it, as a CIDR:
a request from a trusted proxy is then from the rightmost address in
`X-Forwarded-For` that is not itself a trusted proxy. nginx appends the address
with `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`, and Caddy
does by default. A request from anywhere else is from its own address, whatever
`X-Forwarded-For` it sends.

## 5. Upgrades

* **Supported path:** any version to the next minor version, directly. Skipping
  minors is supported when release notes don't say otherwise; CI tests an
  upgrade from v0.1.0 on both dialects ([storage §3](08-storage.md#3-migrations)).
* **Procedure:** back up with `wickframe backup` (keeping the secret key
  separately, [storage §5](08-storage.md#5-backup-and-restore-fr-ops-04)),
  replace the binary or image, start.
  Migrations run automatically under a lock. `/readyz` turns ready after
  migrations complete.
* **Rollback:** stop N, restore the backup taken before the upgrade with N−1's
  `wickframe restore --force`, and start N−1. Startup refuses a schema newer than
  the binary's ([storage §3](08-storage.md#3-migrations)), so N−1 does not start
  on a database that N migrated. Planned: a compatibility marker on expand-only
  migrations, so that N−1 can run against a schema migrated by N without restoring
  the backup.
* The desktop app updates in-app from signed releases (Wails updater, ADR-0009),
  and always backs up the SQLite file first.

## 6. Resource guidance

| Deployment | CPU | RAM | Disk |
|---|---|---|---|
| Personal (desktop or CLI) | any modern | 150–300 MB | 100 MB + candles (~60 MB per 1m instrument-year) |
| Homelab server (≤ 5 users, ≤ 100 instruments) | 1–2 vCPU | 512 MB–1 GB | 5–20 GB |
| Reference server (NFR-PERF-04 load) | 2 vCPU | 4 GB | 50+ GB SSD |
