<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/design/brand/lockup-dark.svg">
    <img src="docs/design/brand/lockup-light.svg" alt="Wickframe" height="48">
  </picture>
</h1>

**Free, open-source, self-hostable charting and technical analysis.**
Professional charts, indicators, drawings and 24/7 alerts that run on your own
machine or server, using market data you connect yourself.

> **Status: pre-alpha.** Milestone M0 is done and M1 (v0.1) is in progress.
> Wickframe is not ready for production use.

What works today:

- Live and historical candles from Binance spot, out of the box with no account,
  and from Kraken and Coinbase spot when you turn them on. A built-in fake market
  serves demo data offline.
- Closed candles are stored, so history you have loaded comes from the database next
  time.
- Bars missed while a stream was down or the server was stopped are fetched from
  the source and appear on an open chart without a reload.
- Bars a source can no longer provide, such as those past Kraken's 720-bar depth or
  missing from Binance during an outage, are marked on the chart instead of joined
  up, and indicators start over after them.
- The chart says when its data may be old: the server or the source is reconnecting,
  or no new bar has come for longer than the timeframe allows.
- Symbol search and a timeframe picker.
- Twelve indicators, each checked against a reference implementation: SMA, EMA,
  WMA, DEMA, TEMA, HMA, VWMA, RSI, Bollinger Bands, ATR, Keltner Channels and
  Donchian Channels.
- Drawings: trend lines, rays, horizontal and vertical lines, rectangles, Fibonacci
  retracements and text labels. They can be moved, restyled, locked, hidden and
  deleted, and are saved on the server, anchored to time and price, so they stay put
  across reloads and timeframes.
- Named layouts: each holds a chart's instrument, timeframe, type, volume,
  indicators, visible range and drawings, and saves itself as you work. Save as,
  rename, delete, and pick the one that opens on start from the menu by the symbol.
- Watchlists beside the chart (W): instruments from any source in named sections,
  each with its last price and change since 00:00 UTC. Drag or Alt+Up/Down to
  reorder; click a row to chart it.

Not built yet: other drawing tools, undo, alerts, accounts and login.

## Why Wickframe?

- **Own your tools:** no subscriptions, and no paywalled indicators or alerts.
- **Own your data:** layouts, drawings, alerts and watchlists live in your own
  database, exportable in open formats. No telemetry.
- **Bring your own data:** connect exchanges and brokers directly with your own
  access. Wickframe never resells or redistributes market data.
- **Correct by design:** every built-in indicator is verified against a reference
  implementation, and charts and alerts share one indicator engine.
- **Easy to run:** one binary or one container. SQLite for personal use, PostgreSQL
  for servers.

## Planned features

| | |
|---|---|
| Charts | Candles, bars, line and area charts; pan and zoom; multi-pane indicators; watchlists; light and dark themes |
| Drawings | Trend lines, rays, horizontal and vertical lines, rectangles, Fibonacci tools, channels, measures, text |
| Indicators | 20+ verified built-ins (MA family, RSI, MACD, Bollinger, ATR, ADX, Ichimoku, VWAP, …); custom scripts later |
| Alerts | Price and indicator conditions, 24/7 in server mode, via webhook (signed), email, Telegram, Discord, ntfy |
| Data | Binance, Kraken and Coinbase at launch; Alpaca (US stocks), CSV import, and more to follow |
| Platform | REST API (OpenAPI 3.1), WebSocket streaming, multi-user server mode, desktop app |

See the [roadmap](docs/product/roadmap.md) for milestones.

## Install

Each tagged release from v0.1 publishes signed archives on
[GitHub Releases](https://github.com/amanuelmr/wickframe/releases) and a signed
image, `ghcr.io/amanuelmr/wickframe`. There is no release yet; until then, build
from source ([Quick start](#quick-start)). Every way opens on a live Binance chart
at <http://127.0.0.1:7317> with no config file. Where Binance is not available,
add `--sources kraken` (or `-e WICKFRAME_SOURCES=kraken`) on the first start.

### Binary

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

### Docker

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
([security](docs/architecture/11-security.md) T1). Back up the `wickframe-data`
volume: it holds the database and the key that seals data source credentials.

### Docker Compose

[`deploy/compose`](deploy/compose) has Wickframe with PostgreSQL 18 in server mode,
and Wickframe alone with SQLite:

```bash
cd deploy/compose
./init-secrets.sh && docker compose up -d               # with PostgreSQL
docker compose -f docker-compose.sqlite.yml up -d       # or with SQLite
docker compose ps                                       # wickframe is healthy
curl -fsS http://127.0.0.1:7317/readyz                  # {"status":"ready"}
```

Pin the image by digest in production: see
[Deployment](docs/architecture/13-deployment.md#4-reference-docker-compose-server-mode).

## Quick start

You need Go 1.27, Node.js (the version in `.nvmrc`), pnpm 12 and make. See
[CONTRIBUTING.md](CONTRIBUTING.md#development-setup) for details.

```bash
git clone https://github.com/amanuelmr/wickframe.git
cd wickframe
make dev
```

Open <http://localhost:5173>. It shows a live chart of Binance's BTC/USDT, with a
watchlist, symbol search and a timeframe picker. Binance spot needs no account
(personal use only, see [Binance's terms](https://www.binance.com/en/terms)). Other
sources are added under Settings → Sources, or passed to the server with `ARGS` on
the first start, before any source is stored. Offline, or where Binance is not
available (it blocks some countries, the US among them), start with the fake market
or another source instead:

```bash
make dev ARGS="--sources fake"     # demo data, no network
make dev ARGS="--sources kraken"
```

## Running `wickframe serve`

`make build` produces a single binary, `bin/wickframe`, with the web UI embedded.
`bin/wickframe serve` serves it and keeps closed candles in a SQLite database.

| Flag | Key | Default | |
|---|---|---|---|
| `--addr` | `server.listen` | `127.0.0.1:7317` | Address to listen on, which must be loopback until there is a login |
| `--data-dir` | `dataDir` | your user data directory | Where the database is kept |
| `--sources` | `sources` | `binance` | Market data sources to store on the first start: `binance`, `kraken`, `coinbase`, or `fake` for offline demo data. After that they are configured in the app |
| `--public-url` | `server.publicURL` | none | URL browsers use to reach the server, such as through a reverse proxy on the same host |

Each key can also be set as a `WICKFRAME_…` environment variable, such as
`WICKFRAME_SERVER_LISTEN`, or in a `wickframe.yaml` named by `--config`; flags win
over the environment, which wins over the file. `wickframe config print --redacted`
shows what `serve` would use and where each value comes from. All keys:
[Configuration](docs/architecture/13-deployment.md#2-configuration).

Turning a source on means its terms of use apply to you; `GET /api/v1/sources` links each one.

The server only answers requests for its own host name. Behind a reverse proxy,
the proxy must pass the browser's `Host` header; see
[Reverse proxy](docs/architecture/13-deployment.md#41-reverse-proxy).

> **Warning:** there is no login yet. Anyone who can reach the server can use it,
> so it only listens on loopback, and refuses to start on any other address.

## Documentation

| | |
|---|---|
| [Product vision](docs/product/vision.md) | Problem, users, goals and non-goals |
| [Requirements](docs/product/requirements.md) | Functional and non-functional requirements |
| [Architecture overview](docs/architecture/00-overview.md) | Start here for the technical design |
| [Architecture decisions](docs/adr/README.md) | Why the system is built this way |
| [Engineering guides](docs/README.md#engineering) | Workflow, layout, standards, releases |

## Technology

Go 1.27 (single binary) · SQLite and PostgreSQL · React 19 + TypeScript 7 + Vite 8 ·
TradingView Lightweight Charts™ v5 (chart rendering) · WebSocket · OpenAPI 3.1 ·
Wails v3 (desktop).

## Contributing

Contributions are welcome. Please read [CONTRIBUTING.md](CONTRIBUTING.md) and our
[Code of Conduct](CODE_OF_CONDUCT.md). Security issues: see [SECURITY.md](SECURITY.md).

## License

Wickframe is licensed under the [GNU Affero General Public License v3.0 only](LICENSE)
([why](docs/adr/0002-license-agpl-3.0.md)).

Chart rendering uses TradingView Lightweight Charts™, Copyright (с) 2025
TradingView, Inc., <https://www.tradingview.com/>, under the Apache License 2.0.
Wickframe is an independent project and is not affiliated with or endorsed by
TradingView.

## Disclaimer

Wickframe is a charting and analysis tool. It does not provide financial advice,
and does not place trades. Market data accuracy depends on your data sources.
Use at your own risk.
