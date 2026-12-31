<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/design/brand/lockup-dark.svg">
    <img src="docs/design/brand/lockup-light.svg" alt="Wickframe" height="48">
  </picture>
</h1>

**Free, open-source, self-hostable charting and technical analysis.**
Professional charts, indicators, drawings and 24/7 alerts that run on your own
machine or server, using market data you connect yourself.

> **Status: pre-alpha.** M3 (v0.5) is complete; M4 (extensibility) is next.
> Wickframe is not ready for production use.

What works today (documentation: <https://amanuelmr.github.io/wickframe/>):

- Live and historical candles from Binance spot, out of the box with no account,
  and from Kraken and Coinbase spot, and Bybit and OKX spot and perpetuals, when you
  turn them on. Currency pairs from OANDA with a free practice token, Sunday to
  Friday 17:00 New York. US stocks and ETFs from
  Alpaca with a free API key, IEX-only on the free plan, with NYSE sessions,
  holidays and early closes, optional extended hours, and breaks between trading
  days on intraday charts. A built-in fake market
  serves demo data offline. A source that fails to connect or load its symbols
  shows the error and retries with backoff.
- Closed candles are stored, so history you have loaded comes from the database next
  time.
- Bars missed while a stream was down or the server was stopped are fetched from
  the source and appear on an open chart without a reload.
- Bars a source can no longer provide, such as those past Kraken's 720-bar depth or
  missing from Binance during an outage, are marked on the chart instead of joined
  up, and indicators start over after them.
- The chart says when its data may be old: the server or the source is reconnecting,
  or no new bar has come for longer than the timeframe allows.
- Candle, bar, line and area charts, symbol search and a timeframe picker. Each
  pane scales linearly, logarithmically or in percent, and a chart exports as a PNG
  with its drawings, legend and source attribution.
- 23 indicators, each checked against a reference implementation: moving averages
  (SMA, EMA, WMA, DEMA, TEMA, HMA, VWMA), oscillators (RSI, MACD, Stochastic, CCI,
  MFI, Williams %R), trend (ADX, Parabolic SAR, Ichimoku Cloud), bands and channels
  (Bollinger, Keltner, Donchian), volume (VWAP, OBV, volume) and ATR. Each has a
  [formula page](internal/indicator/docs).
- Drawings: trend lines, rays, horizontal and vertical lines, rectangles, Fibonacci
  retracements and extensions, parallel channels, text labels, long/short positions
  with their risk/reward, and price and date ranges with what they measure
  ([guide](docs/guide/charts.md)). They can be moved, restyled, locked, hidden and
  deleted, and are saved on the server, anchored to time and price, so they stay put
  across reloads and timeframes.
- Named layouts: each holds a chart's instrument, timeframe, type, volume, scales,
  indicators, visible range and drawings, and saves itself as you work. A layout
  can show a grid of up to four charts, each with its own instrument and timeframe,
  sharing the crosshair, time range, symbol or timeframe as you choose. Save as,
  rename, delete, and pick the one that opens on start from the menu by the symbol.
- Watchlists beside the chart (W): instruments from any source in named sections,
  each with its last price and change since 00:00 UTC. Drag or Alt+Up/Down to
  reorder; click a row to chart it.
- Server mode for several users: sign-in with Argon2id passwords, admins and
  members, a first admin made with a one-time setup token, and each user's
  layouts, drawings and watchlists kept private unless they share them with
  another user, read only or to edit ([guide](docs/guide/sharing.md)). Personal
  mode keeps working with no accounts, on loopback only.
- Alerts on the price or any indicator of a chart: crossings, above and below,
  entering and leaving a channel, and moves by a percentage within a number of
  bars, firing once, once per bar, once per bar close or every time. The server
  evaluates them whether or not a browser is open, with 10,000 alerts within 1 s
  at p95. Bars missed in an outage are evaluated in order once backfilled and
  their firings marked late, and a restart neither loses nor repeats a firing.
  An alert can follow a trend line, ray, horizontal line or rectangle, and moves
  or goes with it. Price alerts show as lines on the chart that drag to a new
  threshold.
  Firings show in each alert's history and are delivered to webhooks (signed),
  email, Telegram, Discord and ntfy, with retries and every attempt recorded
  ([alerts guide](docs/guide/alerts.md)).
- In server mode, single sign-on with any OpenID Connect issuer, passkeys, and
  an authenticator app with recovery codes as a second factor
  ([auth guide](docs/guide/auth.md)).
- Scoped API tokens for scripts (`Authorization: Bearer`), an append-only audit
  log of sign-ins and account changes for admins, and export and import of your
  layouts, drawings, watchlists and alerts as a versioned JSON archive.
- `wickframe backup` and `wickframe restore` for SQLite and PostgreSQL, online and
  optionally without market data, with a restore drill and an upgrade test from
  v0.1.0 in CI ([install guide](docs/guide/install.md#backing-up)).
- Signed archives on [GitHub Releases](https://github.com/amanuelmr/wickframe/releases),
  a signed container image and Docker Compose files ([install guide](docs/guide/install.md)).
- Candle files (CSV or ZIP) import into any instrument, or into a new `csv:` one
  that no source has, and stored candles export as CSV or Parquet
  ([importing guide](docs/guide/importing.md)).
- Charts show raw prices or prices adjusted for splits and dividends, from Alpaca
  or an imported file ([charts guide](docs/guide/charts.md#adjusted-prices)).
- A desktop app for macOS, Windows and Linux: personal mode in its own window,
  with a tray icon, one instance at a time, and a server that admits only that
  window ([guide](docs/guide/desktop.md)).
- A Helm chart for Kubernetes, with SQLite on a volume or an external PostgreSQL,
  published signed to ghcr.io ([guide](docs/guide/kubernetes.md)).
- Accessible to WCAG 2.2 AA: every route works by keyboard alone, reflows to
  320 px and passes an axe audit in both themes, and the chart's bars in view show
  as a data table for screen readers ([audit](docs/accessibility.md)).
- Prometheus metrics at `/metrics`, with alerting rules and four Grafana
  dashboards that the Compose files start under an `observability` profile
  ([observability](docs/architecture/12-observability.md#31-dashboards-and-alerting-rules)).
- The performance budgets are measured and checked in CI: first paint of 5,000
  bars with 3 indicators within 1 s, and pan and zoom over 20,000 bars at 55 fps
  or more ([performance](docs/perf.md)). Restart and outage recovery and 200
  WebSocket clients on 500 instruments are tested nightly.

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
| Data | Binance, Kraken and Coinbase at launch; Alpaca (US stocks), OANDA (FX), Bybit, OKX, CSV import, and more to follow |
| Platform | REST API (OpenAPI 3.1), WebSocket streaming, multi-user server mode, desktop app |

See the [roadmap](docs/product/roadmap.md) for milestones.

## Install

- **Server:** signed release archives, a signed container image and two Docker
  Compose files: see the [install guide](docs/guide/install.md), which also covers
  verifying a download, the first start, upgrading and rolling back.
- **Kubernetes:** `helm install wickframe oci://ghcr.io/amanuelmr/charts/wickframe --version <version>`,
  with the secrets and values in the [Kubernetes guide](docs/guide/kubernetes.md).
- **Desktop:** download `wickframe-desktop_<version>_<os>_<arch>` from
  [GitHub Releases](https://github.com/amanuelmr/wickframe/releases), a zip for
  macOS and Windows and a tar.gz for Linux. The app is not code-signed; the
  [desktop guide](docs/guide/desktop.md) shows how to verify and open it.

To build from source, see the [Quick start](#quick-start).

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
