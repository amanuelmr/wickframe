# 04 · Market Data: Connectors, Ingestion, Aggregation, Backfill

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-DATA-01…15, NFR-PERF-03/07, NFR-REL-02 |
| **Decisions** | [ADR-0006](../adr/0006-bring-your-own-market-data.md), [ADR-0016](../adr/0016-connector-extension-model.md) |

## 1. Overview

```mermaid
flowchart LR
    subgraph src["Source (external)"]
        rest["REST history"]
        wsx["WebSocket stream"]
    end
    subgraph c["Connector adapter"]
        lim["Rate limiter<br/>(per source)"]
        norm["Normaliser<br/>(native → Candle)"]
    end
    subgraph p["Candle pipeline (internal/marketdata)"]
        val["Validator<br/>(invariants)"]
        agg["Aggregator<br/>(derive timeframes)"]
        pub["Publisher"]
    end
    bus{{"Bus"}}
    pers["Persister<br/>(batched upserts)"]
    db[("candles")]
    hist["History service<br/>(cache-first)"]

    rest --> lim --> norm
    wsx --> norm
    norm --> val --> agg --> pub --> bus
    bus -- lossless --> pers --> db
    hist -- "read" --> db
    hist -- "fill missing ranges" --> lim
```

### 1.1 On-demand streaming

A series (an instrument in one timeframe) is streamed only while something uses
it. A WebSocket subscription is a user today; alert rules will be users later.
Streaming every active instrument in every timeframe would mean thousands of
Binance streams that nobody watches.

* **Use counts.** One stream manager per enabled source counts the users of each
  series. The first user starts the series. When the count falls to zero, the
  series stops after **60 s**, unless a user returns first. A chart that switches
  timeframe and back, a page reload, or a client reconnecting with backoff (capped
  at 30 s, [real-time §2.6](05-realtime.md#26-close-codes)) then finds the series
  still streaming, instead of making the source unsubscribe and subscribe again.
  The cost is at most a minute of one unwatched stream.
* **Connections.** A source's series are packed onto connections of at most
  `Limits.MaxStreamsPerConnection` streams (Binance: 1024). A new series joins the
  first connection with room, or opens a new one; a connection whose last series
  stops is closed.
* **Changing a running connection.** The manager hands each connection's stream
  its new set of series, and the connector changes the subscriptions on the open
  connection (Binance: paced `SUBSCRIBE` and `UNSUBSCRIBE` messages). Adding or
  removing one series never reconnects the others, so they lose no updates.
* **Reconnects.** When a connection fails, the manager restarts it with its
  current series after exponential backoff with full jitter (1 s to 1 min),
  satisfying FR-DATA-09; backfilling the missed bars is gap tracking's job (§7).
* **Persistence.** The publisher also publishes every closed bar on the
  `candle.closed` topic, and the persister holds one lossless subscription to it
  (§5.4). Only streamed series are persisted; the history of any other series
  comes from the source through cache-first loading (§6) when a chart asks.

## 2. Connector contract

Every connector implements `marketdata.Connector`
([components §4.1](02-components.md#41-market-data-connector-port)) and declares
`ConnectorInfo`:

| Field | Purpose |
|---|---|
| `id`, `name`, `version` | Identity, for example `binance` / "Binance" / `1.0.0` |
| `termsURL` | The source's API terms of use (shown in the UI; ADR-0006 rule 3) |
| `auth` | `none` · `api_key` · `api_key_secret` · `oauth` |
| `freshness` | `realtime` · `delayed(<duration>)` · `eod`; may depend on the user's plan |
| `nativeTimeframes` | Timeframes available from the source's history endpoint |
| `streamTimeframes` | Timeframes available as live kline streams (may differ from history) |
| `capabilities` | `trades`, `orderbook`, `extended_hours`, `corporate_actions`, `bulk_history`, `every_period` (a bar for every period, at zero volume without trades, as Binance has; Kraken and Coinbase leave such periods out) |
| `limits` | Documented request-weight budgets, max bars per request, max streams per connection, connection-attempt caps |
| `settingsSchema` | JSON Schema for user settings (for example a host variant, API key fields) |

**Responsibilities split.** Connectors translate protocol and format, and nothing
else. The core owns retries, reconnect supervision, validation, aggregation,
persistence and gap tracking. This keeps connectors small, and makes their
behaviour uniform and testable. The one exception: a connector retries a page
itself after a 429, waiting out the host's pause, so a paged request keeps its
progress.

**Conformance kit** (`pkg/connectortest`): every connector must pass, against
recorded fixtures:

* Instrument parsing (precision, kinds).
* History pagination and boundary correctness (no overlap, no holes for liquid
  instruments), and an empty answer for a range without bars.
* Forming-to-closed transitions.
* Correct handling of the source's error and rate-limit responses.
* Context cancellation (no goroutine leaks).
* A dropped connection ends the stream with an error, so the core reconnects
  and backfills.
* Metadata completeness (ADR-0006 confirmation).

## 3. Built-in connector plan

Facts were checked against official documentation on 2026-11-13. Connectors must
re-verify them when implemented, because sources change their limits.

| Priority | Connector | Auth | History endpoint and limits | Real-time | Notes |
|---|---|---|---|---|---|
| **M1** | **Binance family**: spot, USD-M futures, Binance.US (host variants of one connector) | None for market data | Spot `GET /api/v3/klines`, weight 2, max **1000** bars per request (verified live: requesting 1500 returns 1000); `endTime` includes a bar opening at it. Weight-based limits per IP: 6000 per minute in `exchangeInfo.rateLimits`, used weight in the `X-MBX-USED-WEIGHT-1M` header. A 429 must back off and honour `Retry-After`; ignoring it escalates to 418 IP bans of 2 minutes to 3 days. Re-verified 2026-11-21, no changes. Market-data-only hosts: `data-api.binance.vision`, `data-stream.binance.vision`. | WS `@kline_<tf>`, `@trade`, `@ticker`. Connection lifetime max 24 h; the server pings every 20 s (spot) and expects a pong within 1 min; max 5 incoming messages per second; 1024 streams per connection; 300 connection attempts per 5 min per IP. USD-M: `fstream` with routed paths (`/public`, `/market`). | Binance is restricted for US users; Binance.US is the variant for them. Bulk historical ZIPs at `data.binance.vision` for fast backfill. There are no separate API terms: the developer docs point to the general Terms of Use, which license Binance content for non-commercial personal or internal business use (clause 27, effective 2026-10-27). Personal self-hosted use fits; showing Binance data to other users in server mode needs review, as for Coinbase. |
| **M1** | **Kraken** | None | `GET /0/public/OHLC` returns the newest **720** closed bars plus the forming one, whatever `since` asks for (verified live 2026-12-06); deeper history via user-imported CSV. Errors come in the body of an HTTP 200 (`EQuery:Unknown asset pair`, `EAPI:Rate limit exceeded`, `EService:Unavailable`); any other status comes from Cloudflare in front of it. No limit is documented for public calls, so the connector sends one a second. | WS v2 `wss://ws.kraken.com/v2`, channel `ohlc`: one interval per symbol on a connection; an update on each trade carries the bar's running values, with no closed flag; a heartbeat every second once subscribed; an idle connection closes after about a minute. Cloudflare allows about 150 connection attempts per IP in 10 min, then bans the IP for 10 min. | Intervals: 1, 5, 15, 30, 60, 240, 1440, 10080 (weeks from **Thursday**) and 21600 (15 days) minutes. A minute without trades comes as a bar at the previous close with a count of 0, which the connector drops (03 §2.4 invariant 6). Native: 1m, 5m, 15m, 30m, 1h, 4h, 1D. Derived: 3m from 1m; 2h and 6h from 1h; 12h from 4h; 1W and 1M from 1D. Live, every series is built from the 1m `ohlc` stream, a bar closing when the next opens; checked live, the last update of each bar equals its REST bar. `HistoryDepth` 720. Terms: no separate API terms; the [Global Terms](https://www.kraken.com/legal/global-terms) license Kraken content for the user's own benefit, and also bar third-party applications that interact with it without Kraken's written consent, which needs review as for Binance. |
| **M1** | **Coinbase Advanced Trade** | None for public endpoints | `GET /api/v3/brokerage/market/products/{id}/candles`, max **350** bars per request (more is a 400), newest first, both ends of the range included, the forming bar too (verified live 2026-12-06). History reaches back to the listing (BTC-USD daily from 2015-07-20). Errors are JSON bodies with `error` and `message`; an unknown product is a 400. No limit is documented for public calls, so the connector sends at most 10 a second, the Exchange API's public limit; the 350-bar requests of one history load go out together within it. | WS `advanced-trade-ws.coinbase.com`, no auth for public channels; subscribe within 5 s; 8 connections and 8 unauthenticated messages a second per IP. The `candles` channel is **5-minute only** and updates about every 10 s, too seldom to close a bar with its last trades, so live 1m bars are **built from `market_trades`**. Trades come newest first, several at one time, so they are ordered by trade ID. `heartbeats` every second give the server time; `sequence_num` counts the connection's messages, and a gap ends the stream so the core backfills. | Granularities: 1m, 5m, 15m, 30m, 1h, 2h, 4h, 6h, 1D, all native. Derived: 3m from 1m; 12h from 6h; 1W and 1M from 1D. A minute without trades has no candle. Live, a minute is sent only if the stream saw it from its start, and closes when a heartbeat passes its end plus 2 s, or a later trade arrives. Checked live, built bars have REST's volume, but REST's high and low are sometimes inside the traded range and its open sometimes the previous close, so a built bar can differ slightly from the bar a backfill later loads. `HistoryDepth` 0. Market Data Terms restrict redistribution and display to third parties. Personal use within a self-hosted install is the intended mode (ADR-0006). The terms document predates the Advanced Trade rename, and its page refused automated reads on 2026-12-06, so it is flagged for re-review. |
| **M2** | **Alpaca** (US stocks and ETFs) | User's API key and secret, in the source's encrypted credentials | `GET data.alpaca.markets/v2/stocks/bars`, up to 10,000 points per request, `page_token` paging, both ends of the range included; the connector asks for `adjustment=raw` and `feed=iex` unless the source sets `sip` (the free plan cannot query the latest 15 min of SIP). 200 requests a minute on the free plan, 10,000 on Algo Trader Plus; a 429 carries `X-RateLimit-Reset` (Unix seconds) rather than `Retry-After`, and the connector pauses the host until then. 401 is a wrong key and 403 a plan that does not cover the request, both refused for good. Re-verified 2026-12-25. | WS `stream.data.alpaca.markets/v2/{iex,sip}`: authenticate within 10 s; channels `bars` (each minute, closed, right after it ends, extended hours included), `updatedBars` (a minute again after late trades, sent as a correction) and `dailyBars` (the day so far, after each minute). The free plan streams 30 symbols on 1 connection: error 405 and 406. No heartbeat, and silence outside trading hours, so the connector pings every 10 s. | Assets from `GET /v2/assets?status=active&asset_class=us_equity` on `paper-api.alpaca.markets` for paper keys or `api.alpaca.markets` for live ones; tradable ones off OTC are listed, all as equities, since Alpaca does not mark ETFs. Native: 1m, 5m, 15m, 30m, 1D. Derived: 3m from 1m; 1h to 12h from 30m, counted from 09:30 New York (§2.5 of the domain model); 1W and 1M from 1D. Daily bars, which Alpaca labels at New York midnight, are labelled by trading date; a streamed day closes a minute after its session. Extended hours, the feed and the key's account are source settings. The free plan is IEX only, one exchange's trades, so the UI shows "IEX only" beside the freshness. The `corrections` channel is for trades only, so bars need none. Terms: Alpaca's [Terms and Conditions](https://s3.amazonaws.com/files.alpaca.markets/disclosures/library/TermsAndConditions.pdf), not yet reviewed for redistribution. |
| **M2** | **CSV / ZIP import** | — | User files: the documented Wickframe CSV, Binance bulk ZIP layout, Kraken OHLCVT CSV (§6.1) | — | Covers FX and deep history with no terms-of-use exposure. |
| M3 | OANDA (FX) | User's token | Max 5000 candles per request; 100 requests/s and 2 new connections/s recommended; daily alignment 17:00 New York, kept, with days labelled by trading date | **Chunked HTTP pricing stream** (NDJSON), not WebSocket; heartbeats every 5 s; at most 4 prices/s per instrument, 20 streams per IP; 1m bars built from midpoints | Verified 2026-12-28. Currency pairs only, on the `fx` session. |
| M3 | Bybit v5, OKX v5 | None | Bybit 1000 bars per request, 600 requests per 5 s per IP; OKX 300 bars per request from `history-candles`, which also serves recent bars, 20 requests per 2 s; OKX `6H` and longer align to UTC+8, so the `utc` bars are used | WS with client-sent pings (Bybit `{"op":"ping"}`, OKX `ping`); OKX closes after 30 s without data | Verified 2026-12-28. Geo restrictions apply to some users: HTTP 403, Bybit `retCode` 10009, OKX code 51155, reported as a region refusal. Bybit: one market (spot or linear) per source. |
| Later | Interactive Brokers (Web API) | User's session via a local gateway | Strict pacing rules | `smd` WS topic | Requires a funded account and market-data subscriptions. |
| Never bundled | Unofficial or scraped sources (for example Yahoo endpoints) | — | — | — | ADR-0006 rule 4: third-party plugins only. |

## 4. Rate limiting and connection management

* **Per-source limiter.** A weighted token bucket per `(source, host, limit class)`,
  configured from `ConnectorInfo.limits`, and **continuously corrected from
  response headers** where the source provides them (for example Binance's used-weight
  headers). Every request reserves its weight before sending.
* **Back-off on limit responses:** honour `Retry-After`; otherwise exponential
  backoff with full jitter (base 1 s, cap 5 min). A limit response pauses *all*
  requests to that host, not just the one that failed. A firewall block (an
  HTTP 403, such as Binance's WAF limit) also pauses the host, for its
  `Retry-After` or a minute, and fails the request as transient.
* **Connection budget:** connection attempts are themselves rate-limited per
  source (respecting caps such as Binance's 300 per 5 min and Kraken's attempt
  limits).
* **Stream multiplexing:** subscriptions are packed into the fewest connections
  allowed (for example up to 1024 streams per Binance connection), respecting
  per-connection message-rate limits for subscribe and unsubscribe bursts (batched
  and paced).
* **Proactive rotation:** connections with a maximum lifetime (Binance: 24 h) are
  replaced **before** expiry with make-before-break: open the new connection,
  subscribe, confirm the first message, then close the old one. This avoids a data
  hole.
* **Heartbeats:** each connector declares its keepalive rule (server ping and
  client pong, or client-sent ping). Missing heartbeats beyond 2× the interval mark
  the stream as dead → reconnect (NFR-REL-02: detection ≤ 30 s).

## 5. Candle pipeline

### 5.1 Normalise and validate

Connectors emit `CandleUpdate{instrument, tf, candle, state, sourceSeq}`. Prices
and volumes are parsed from the source's decimal strings with
`feed.ParseDecimal`, which accepts only plain decimals and finite values.
`strconv.ParseFloat` alone also accepts `NaN`, `Inf`, hex floats and underscores. The validator enforces the
[candle invariants](03-domain-model.md#24-candle) and rejects invalid updates,
logging and counting them.

### 5.2 Aggregation (derived timeframes)

For timeframes that are not native, the aggregator builds candles from a finer
native series. The preference order is: native kline stream → finer native kline
→ trades.

| Rule | Detail |
|---|---|
| Open | Open of the first constituent bar |
| High / Low | Max / min of the constituents |
| Close | Close of the last constituent |
| Volume | Sum |
| Boundaries | Per the timeframe alignment and the instrument's daily boundary policy ([domain §2.3](03-domain-model.md#23-timeframe)) |
| Forming → closed | A derived bar closes when its last constituent closes, or, where the source has no bar for it, when a constituent of a later bucket arrives. A bar built from trades closes when the source's clock passes the bucket end plus a grace window (2 s), which absorbs late trades. |
| From trades | Bucket by the **exchange trade timestamp**, never by arrival time. |

The aggregator is a pure, deterministic function, tested with property-based tests
(for example: aggregating 1m to 5m to 15m equals aggregating 1m to 15m directly).

How it works today (M1): `marketdata.Derive` wraps every connector. A timeframe
the source lacks is built from the coarsest timeframe it has whose bars nest in
it, from `NativeTimeframes` for history and from `StreamTimeframes` for streams,
so each timeframe has one chain per source (§3). Streams and history share the
fold, oldest constituent first. When a derived series starts streaming, its
bucket's earlier bars are loaded with history, coarsest timeframe first, so a
month takes a few requests and its first bar is complete. That bar's volume may
then differ from history's in the last bits, because it is summed from other
constituents.

### 5.3 Publishing

Validated candles are published on the bus under the topic
`candle.<instrument_id>.<tf>` ([real-time](05-realtime.md)). Closed and corrected
candles are always published; forming updates may be conflated for UI subscribers.

### 5.4 Persistence

The persister holds a lossless subscription to the `candle.closed` topic, which
carries the closed bars of every streamed series (§1.1), and **batch-upserts** (up to 500 rows
or 250 ms, whichever comes first) using `INSERT … ON CONFLICT (instrument_id, tf, t)
DO UPDATE`. Only closed bars are persisted by default. The forming bar lives in
memory and is re-derived after a restart from the source plus a REST
re-fetch of the last N bars.

## 6. History loading (cache-first)

When a chart requests `(instrument, tf, from, to)`:

1. **Plan:** compute the requested range. Query the local **coverage index**
   (contiguous ranges known to be complete for this series) to find missing
   sub-ranges.
2. **Serve what is local** immediately when the request allows partial results,
   so the chart renders before the network returns.
3. **Fetch missing ranges** from the source (natively, or by fetching the finer
   timeframe and aggregating), paginated, oldest first, through the limiter.
   Concurrent requests for the same range are **de-duplicated** (single-flight).
4. **Upsert and extend coverage.** Sparse periods with no bars from the source are
   recorded as covered (empty), not as gaps. A page the fetched range leaves
   short, because the source has no bar for a period without trades, fetches
   the range before it too. When a range has no bars at all, one request for
   the source's daily bars before it finds the newest earlier day with trades,
   and the next range starts there; only when that finds none either does
   history end. One load asks the source for at most three ranges and probes,
   and returns what it has with where to go on, so a sparse series pages
   back over several requests.
5. **Return** the merged result.

Depth limits: a source's history depth (`Limits.HistoryDepth`, for example Kraken's 720 bars) is reported
to the UI as `historyComplete`. There the chart says "No more history from this
source" and links to the import screen (§6.1), and stops asking. The depth counts bars of the timeframe a
series is built from, so Kraken keeps 720 1m bars but 240 3m ones. History
loads ask for nothing older than the oldest bar the source keeps, and so never
record an older period as covered. `historyComplete` means the server knows no
older bars exist: the source's depth is reached, or the source has none. A
short or empty page is not the end; its `nextTo` says where to go on.

### 6.1 Imported candles

Admins import candles from files (FR-DATA-10), in the layouts of the
[import guide](../guide/importing.md): one file into one timeframe of one
instrument. The importer checks every row first (order, alignment to the
timeframe, closed bars, §5.1's invariants) and writes nothing from a file with
bad rows unless told to skip them. An import into `csv:SYMBOL` makes the
instrument if missing, 24x7 in UTC, its tick size the finest price step the
file uses. `csv` is a reserved source slug with no connector, so history of
those instruments is read from the store only.

Precedence: imported bars are stored with `imported` set
([storage §1.1](08-storage.md#11-market-data-module-marketdata)), and
the candle upsert keeps that row against any source bar, whatever its `rev`. A
later import replaces any bar at its times. An import records no coverage, so
within a source's depth the source still loads and fills the holes between
imported bars; beyond it, history serves the imported bars and the rest is the
gap §7 marks. Nothing is joined or filled in: a hole in the file stays one.
Derived timeframes are not built from imported bars.

Imports run one at a time under the supervisor; uploaded files wait, checked,
up to an hour to be started.

## 7. Gap detection and backfill

| Trigger | Action |
|---|---|
| Stream reconnect after an outage, or a series starting again after a server restart or a linger | Record a `disconnect` gap for the bars between the newest bar both stored and streamed and the series' first closed bar since its stream started, if any are missing. REST-fetch that range, upsert, publish the recovered closed bars **in order** (the alert engine evaluates them and marks resulting events `late`, FR-ALERT-10), then mark the gap `backfilled`. |
| Sequence discontinuity (sources with sequence numbers, for example Coinbase) | Same as above, for the affected window. |
| Source cannot provide the range (older than its history depth, or refused for good, such as a symbol delisted since) | Fetch the part within the depth, mark the gap `unrecoverable` and show it on the chart (FR-DATA-08). |
| Scheduled audit (every 6 h) | Scan recent coverage for unexpected holes on liquid instruments, and backfill them. |

How backfill works today (M1):

* **Detection.** The stream manager marks each series' first closed bar after
  its stream starts or restarts, with the newest closed bar it streamed
  before. Gap tracking starts the gap after the older of that bar and the
  newest stored one. A history load while the stream is down stores bars that
  live subscribers, such as the indicator cache, never receive, so the newest
  stored bar alone would leave them out of the gap. After a server restart or
  a linger there is no streamed bar, and the newest stored one is used. A
  series with no stored bar gets no gap; its history loads cache-first (§6).
  A chart does not wait for the gap: its subscription's `lastClosedT` is the
  bar before the forming one, so its first history load fetches the bars
  missed while the server was stopped, and any history load that runs first,
  such as an indicator's, leaves no gap to record.
* **Backfill.** One worker fills the pending gaps, oldest first, through the
  history service's fill, so it shares the limiter and the per-series
  single-flight with chart loads. A range the source has no bars for (a halt)
  is recorded as covered and the gap is `backfilled`. A gap whose backfill
  fails waits out its own backoff (1 s to 1 min) while the others carry on.
  A refusal the connector marks `ErrRefused` (Binance: an HTTP 4xx other than
  403, a firewall block that may be a rate limit, 408, 418 and 429) makes the gap `unrecoverable`; any other error is taken as
  transient. Gaps still pending when the server starts are picked up then;
  gaps of a source that is not enabled stay pending.
* **Publishing.** Recovered bars are published on `candle.closed` only, with
  the revision the store holds, which is the higher of the source's and any
  live correction's. They are not published on the series topic, whose newest
  closed bar seeds new UI subscribers (§1.1 of [real-time](05-realtime.md)).
  Charts learn of the backfill from a `backfilled` message and reload their
  history ([real-time §2.4](05-realtime.md#24-server--client)).
* **Coverage.** Only history fills record coverage. The persister stores live
  bars without it, so a missed stretch between covered and live bars stays
  uncovered and a history load fetches it.
* **Unrecoverable gaps found by history loads.** Two more cases are recorded
  as `unrecoverable` gaps with reason `source_missing`, once each. A page read
  from a source with `every_period` holds every bar the source has in its span,
  so a period missing between two of its bars is an outage of the source. And
  when a load reaches past the source's depth, the stretch between the newest
  stored bar older than the depth and the oldest bar the source keeps, where no
  load covered it, is gone from the source. A period without trades of a
  source without `every_period` is never a gap: it is covered (§6). A page
  read that finds a bar inside an unrecoverable gap, as when the source served
  a just-closed bar late, marks that gap `backfilled`; for an `every_period`
  source the holes still left are then recorded again, which trims the gap.

## 8. Instrument catalogue

* Loaded per source on enable, and refreshed daily (with jitter). Changes are
  recorded as differences (new, delisted, precision changed).
* Precision (tick and lot size) is read from source metadata (for example Binance
  `exchangeInfo` filters, OKX `tickSz`).
* Instrument search is served locally (an indexed prefix search over symbol and
  display name), never by calling the source on every keystroke.

## 9. Corporate actions (M3)

Raw bars are stored as received, together with a `corporate_actions` table
(splits, dividends). Adjustment (`raw`, `split`, `split_div`) is applied **when
bars are read**, so changing the setting needs no re-download. Sources default
differently (for example Alpaca returns raw, Polygon/Massive returns adjusted), so
connectors must request **raw** data and the corporate actions explicitly.

* **Storage.** One row per instrument, ex-date and kind: a split's ratio (shares
  after one share before, so 4 for 4-for-1 and 0.1 for 1-for-10) or a cash
  dividend per share. Actions of the same date and kind are merged, splits
  multiplied and dividends added. A fetch or an import replaces an instrument's
  whole set.
* **Sources.** A connector that provides actions implements `ActionSource`; the
  Alpaca connector reads the splits and cash dividends of its corporate actions
  API. They are fetched when an adjusted series is read, at most every 12 hours
  per instrument and 10 minutes after a failure, which is logged while the stored
  actions are used. For any instrument, an admin can import them as a CSV with the
  columns `ex_date,kind,value`; a source that provides actions replaces an import
  when it is next asked.
* **Adjustment.** A bar opening before an ex-date is adjusted for it: for intraday
  timeframes the ex-date starts at midnight in the instrument's time zone, and for
  daily and longer bars, labelled with their trading date, on that date. A split
  divides prices and multiplies volume by its ratio. With `split_div`, a dividend
  also multiplies prices by `1 − dividend / close`, the close of the series' last
  stored bar before the ex-date, kept once found so every page uses the same factor.
  Only actions whose ex-date has come count.
* **No mixing.** Each adjusted read carries a token naming the actions applied, and
  the ex-date of the next action. Pages with different tokens are never shown
  together: the chart loads anew instead, and also when a live bar reaches that
  ex-date. Indicator series are cached per adjustment, so a raw and an adjusted
  series never share an entry, and an adjusted one loads again when its actions
  change or a bar reaches the next ex-date. Live candles are sent raw: bars since the
  last ex-date read the same either way.
* **Alerts** evaluate raw bars (07-alerts §2).
* **Export** (FR-DATA-15) writes the stored raw bars, as the Wickframe CSV or
  Parquet, streamed a page at a time.

## 10. Metrics (subset)

| Metric | Type | Labels |
|---|---|---|
| `wickframe_source_up` | gauge | `source` |
| `wickframe_source_state` | gauge, 1 for the source's state and 0 for the others | `source`, `state` (`connected`, `connecting`, `error`, `disabled`) |
| `wickframe_catalogue_sync_duration_seconds` | histogram | `source` |
| `wickframe_source_messages_total` | counter | `source`, `kind` |
| `wickframe_source_reconnects_total` | counter | `source`, `reason` |
| `wickframe_source_request_duration_seconds` | histogram | `source`, `endpoint` |
| `wickframe_source_ratelimit_waits_total` | counter | `source` |
| `wickframe_candles_rejected_total` | counter | `source`, `reason` |
| `wickframe_candle_ingest_lag_seconds` | histogram | `source` (exchange event time → published) |
| `wickframe_gaps_open` | gauge | `source`, `status` |

Labels never include instrument symbols, to bound cardinality
([observability](12-observability.md)).
