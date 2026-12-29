# 05 · Real-time: Event Hub and WebSocket Protocol

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-DATA-06, FR-API-02, NFR-PERF-03/04, NFR-REL-05 |
| **Decisions** | [ADR-0008](../adr/0008-realtime-transport.md), [ADR-0010](../adr/0010-single-indicator-engine.md) |

## 1. Internal event hub (`internal/bus`)

### 1.1 Topics

| Topic | Payload | Producers | Consumers |
|---|---|---|---|
| `candle.<instrument_id>.<tf>` | `CandleEvent{candle, state, rev}` | candle pipeline | persister (lossless), indicator cache (lossless), alert engine (lossless), WS gateway (conflating) |
| `indicator.<series_key>` | `IndicatorEvent{t, outputs, state}` | indicator cache | WS gateway (conflating), alert engine (in-process call) |
| `source.status.<source_id>` | `SourceStatus` | connector supervisor | WS gateway, UI status, alert engine (marks alerts degraded) |
| `alert.fired` | `AlertEvent` | alert engine | notify outbox (written transactionally, not via bus), WS gateway (to the owner) |
| `candle.<instrument_id>.<tf>` on the backfill hub | `Gap` (range and final status) | gap tracking | WS gateway (lossless, from the next event, so a new subscriber is not sent old gaps) |
| `candle.<instrument_id>.<tf>` on the status hub | `StreamState` (`connected`, `disconnected` or `disabled`) | stream supervisor, when a series' stream ends and at its first update after it starts; source registry, `disabled` when the series' source is disabled or deleted | WS gateway (conflating, from the current state) |

`series_key` = `<instrument_id>.<tf>.<indicator_id>.v<version>.<canonical_params>`, where the
canonical params are the resolved params as a sorted, URL-encoded query string
([indicators §4](06-indicators.md#4-series-cache-and-sharing)).

### 1.2 Delivery classes

| Class | Used by | Queue | When full |
|---|---|---|---|
| **Lossless** | persister, indicator cache, alert engine | Bounded (default 4,096 events) | The publisher **blocks** (back-pressure reaches the connector read loop). If blocked > 5 s: error log, `wickframe_bus_stall_seconds` increments, the consumer is flagged for **resync from storage**. Never a silent drop. |
| **Conflating** | WS client sessions | Bounded map keyed by topic. The forming-bar slot is overwritten by newer updates; closed-bar events are appended to a small FIFO (default 256). | If the FIFO overflows: the session is marked *lagging*. If lagging > 10 s → disconnect with close code **1013**; the client resyncs on reconnect. |

Publishing to conflating subscribers is **non-blocking**, so a slow browser can
never slow ingestion or alerts (NFR-REL-05).

### 1.3 Ordering

Within a topic, events are delivered in publish order. There is no ordering
guarantee across topics. Each `CandleEvent` carries `(t, state, rev)`, so
consumers can discard stale updates: an update is stale if its `t` is older than
the last closed bar, or it has the same `t` with a lower `rev`.

## 2. WebSocket protocol `wickframe.v1`

### 2.1 Connection

* Endpoint: `GET /api/v1/ws`, with sub-protocol `Sec-WebSocket-Protocol: wickframe.v1`.
  The server rejects unknown sub-protocols.
* **Authentication:**
  * Browsers use the session cookie. The server validates the **`Origin`** header
    against the configured public origin (`--public-url`; cross-site WebSocket
    hijacking protection) and refuses any other with `403` before the upgrade, so
    a cross-site page never gets a socket. In personal mode on loopback, the
    server's own origin and the Vite dev server's are allowed. Origins compare
    without case or default ports. Every request, the upgrade included, must also
    carry one of the server's own names in `Host` (DNS rebinding protection);
    others get `421`. A request without
    `Origin` does not come from a browser page and is allowed.
  * Programmatic clients send `Authorization: Bearer <token>` on the upgrade
    request.
  * Tokens are **never** accepted in query strings, because URLs end up in logs.
* Frames are JSON text frames (encoded with `encoding/json/v2`, GA in Go 1.27).
  Maximum inbound message size is 64 KiB. permessage-deflate is **off** by default
  (small, frequent messages; CPU cost); configurable.
* Keepalive: the server sends WebSocket ping frames every 20 s; a missing pong
  within 40 s drops the connection without a close frame, since the peer is not
  answering.

### 2.2 Envelope

```jsonc
// every message
{ "type": "<message type>", "id": "<client correlation id, optional>", "...": "..." }
```

### 2.3 Client → server

| `type` | Fields | Description |
|---|---|---|
| `subscribe` | `sub` (client-chosen subscription id), `channel` (`candles`), `instrument` (`binance:BTCUSDT`), `tf` (`1m`…`1M`), `indicators` (optional list of `{key, id, params}`), `adjust` (optional: `raw`, `split` or `split_div`, the bars the indicators are computed on; candles are sent raw) | Starts streaming. The server first replies `subscribed`, then sends updates. |
| `unsubscribe` | `sub` | Stops a subscription. |
| `subscribe` | `sub`, `channel: "summary"`, `instruments` (1 to 100 instrument keys) | Low-rate summaries of many instruments, for watchlists: each one's last price, the price its UTC day opened at and its stream's state. The server first replies `subscribed`, then sends `summary` messages. |
| `subscribe` | `sub`, `channel: "status"` | Source and system status updates. |
| `subscribe` | `sub`, `channel: "alerts"` | The owner's alert firings in real time. |
| `subscribe` | `sub`, `channel: "layout"`, `layout` (a layout id) | Changes to a layout the user owns or that is shared with them (FR-USER-05), so a chart open on it follows changes made in another tab or by another user. The server first replies `subscribed`, then sends `layout` messages. A layout the user may not see → `error` with `code: "not_found"`. |
| `ping` | — | Application-level ping (for environments that hide WS control frames). |

Limits: at most 200 active subscriptions per connection, and 20 subscribe or
unsubscribe messages per second (token bucket). Violations → `error` with
`code: "rate_limited"`.

A summary subscription counts as one of the 200. The distinct instruments that one
connection's summary subscriptions hold are capped at 300; a subscribe that would
go over → `error` with `code: "limit_exceeded"`, and nothing changes. To change the
instruments it summarises, as a watchlist scrolls, the client subscribes the new
list under a new `sub` before it unsubscribes the old one, so the series both hold
keep streaming.

Each entry of `indicators` names an indicator of the catalogue (`id`) with its
`params` (defaults where left out), under a `key` unique in the subscription
that its `indicator` messages carry. A subscription lists at most 10; more →
`error` with `code: "limit_exceeded"`. An unknown `id`, an invalid param or a
repeated `key` → `invalid_message`, naming the `key` and the param, and the
subscription is not made.

### 2.4 Server → client

| `type` | Fields | Description |
|---|---|---|
| `welcome` | `protocol`, `serverVersion`, `sessionId`, `limits` | First message after connect. |
| `subscribed` | `sub`, `seq: 0`, `lastClosedT` (candles), `unknown` (summary: the listed keys the server does not know, which it leaves out, absent when none) | Acknowledges a subscription. **History is not sent over WS**; the client fetches it over REST up to `lastClosedT`, then applies WS updates (see §3). `lastClosedT` is the open time of the bar before the forming one by the server's clock, or of the newest stored bar if the instrument's source is not enabled, so the history includes bars the store lacks, such as those missed while the server was stopped. |
| `candle` | `sub`, `seq`, `t`, `o`, `h`, `l`, `c`, `v`, `state` (`forming` or `closed`), `rev` | Candle update. |
| `summary` | `sub`, `seq`, `items`: `[{instrument, t, c, o, state, seed}]` | The instruments of a summary subscription that changed since its last `summary`, at most one message a second, the first at once. `t` and `c` are the open time and close of the instrument's newest 1m bar, absent before one. `o` is the open of its first 1m bar at or after 00:00 UTC of `t`'s day (of its first 1h bar where the source's 1m history no longer reaches that midnight, such as Kraken's after 12:00), and `null` until the server knows it, which it reads from the store where its coverage reaches and from the source otherwise; on a new day it is `null` again until that day's first bar has closed. `state` is its stream's state, as in `status`, once it has had one. Until the stream's first bar, `t` and `c` come from the newest stored bar that closed within the last day, in the finest intraday timeframe that has one, or else from the source's newest closed 1m bar; `seed` is then the time that bar closed, and is absent once `t` and `c` are live. Each item holds all the server knows of the instrument, so a client replaces its row with it. The server holds each instrument's 1m series for the subscription, the one a 1m chart streams too. |
| `indicator` | `sub`, `seq`, `key`, `t`, `values` (`{output: number or null}`), `state` | Indicator values for the same bar, one message per listed indicator, sent right after the related `candle`. `null` is a warm-up or otherwise invalid value. A forming bar's values include every closed bar before it. After a correction `candle`, the message carries the corrected bar's values, which the client applies like the candle; the correction changes the values of the bars after it too, so the client reloads the indicator series. An indicator whose series lacks the bar sends no message. |
| `status` | `sub`, `source`, `state` (`connected`, `degraded`, `delayed`, `disconnected`), `detail` | Source status. On a candles subscription, the state of its series' stream: `connected`, `disconnected` while the source is reconnected, or `disabled` while its source is disabled or deleted. The current state comes first, once the stream has had one, then each change. New states may be added within `wickframe.v1`: a client treats a state it does not know as `disconnected`. The `status` channel is not served yet. |
| `alert` | `sub`, `event` | Alert firing (owner only). |
| `layout` | `sub`, `what` (`layout`, `drawings` or `access`), `instrument` (with `drawings`) | A layout's document or name changed, its drawings on an instrument changed, or who may see it did. It says only what changed: the client reads it again over REST. The server checks the user's access again on each change, and when a share is revoked or the layout is deleted it ends the subscription at once with an `error` whose `code` is `not_found`. |
| `resync` | `sub`, `reason` | The client must refetch from REST and resubscribe (for example after a correction storm or lag). |
| `backfilled` | `sub`, `from`, `to` | The server has recovered the closed bars of its series with `from <= t < to` that it missed while the source's stream was down ([market data §7](04-market-data.md#7-gap-detection-and-backfill)). They are older than bars the chart already shows, so the client loads its history again over REST and holds live updates until it arrives. It reloads the subscription's indicator series too: the server has applied the recovered bars to them before it sends `backfilled`, and sends each subscription's messages in order from one writer, so every `indicator` message after it includes them and any sent without them comes before it. Sent only for gaps closed after the subscription started. |
| `error` | `id` or `sub`, `code`, `message` | Problem Details-style codes: `invalid_message`, `unknown_instrument`, `not_found`, `forbidden`, `rate_limited`, `limit_exceeded`. |
| `pong` | — | Reply to `ping`. |

Example:

```json
{"type":"candle","sub":"c1","seq":418,"t":1794526260000,
 "o":71407.85,"h":71447.23,"l":71407.85,"c":71412.93,"v":4.08906,"state":"forming","rev":0}
```

### 2.5 Sequencing and resync

* `seq` increases by 1 per message **per subscription**. Conflation skips
  *forming* updates but never closed ones, so `seq` gaps are expected and allowed
  for `forming` messages only.
* The client tracks `lastClosedT`. If it receives a closed candle whose `t` is more
  than one bar after its `lastClosedT`, it fetches the missing range over REST.
* After a reconnect, the client resubscribes and backfills via REST from its
  `lastClosedT`. The server keeps no per-client replay buffer, which keeps the
  server stateless across reconnects.

### 2.6 Close codes

| Code | Meaning in Wickframe |
|---|---|
| 1000 | Normal closure (client unsubscribe-all, logout) |
| 1001 | Server shutting down; the client should reconnect with backoff |
| 1008 | Policy violation (auth failure, protocol abuse), or the session or token the connection opened with no longer signs it in; an origin mismatch is refused before the upgrade |
| 1011 | Unexpected server error |
| 1013 | Try again later (lagging client disconnected, server overloaded) |

Clients reconnect with exponential backoff and full jitter (0.5 s → 30 s cap),
except after 1008. Then they reconnect once at once, which succeeds when the
session was only renewed, as when the user confirms who they are, and
otherwise wait for the user to sign in again.

### 2.7 Versioning

The sub-protocol name carries the major version. Additive changes (new message
types or fields) are allowed within `v1`; clients must ignore unknown fields and
types. Breaking changes require `wickframe.v2`, served alongside `v1` for at least
one minor release (NFR-MAINT-05).

## 3. Client data-loading sequence

```mermaid
sequenceDiagram
    participant UI as Chart (browser)
    participant WS as WS gateway
    participant API as REST API
    participant H as History service
    UI->>WS: subscribe {sub:c1, instrument, tf, indicators}
    WS-->>UI: subscribed {sub:c1, lastClosedT:T}
    UI->>API: GET /api/v1/candles?instrument&tf&to=T&limit=2000 (+ indicator series)
    API->>H: cache-first load (may fetch from source)
    H-->>API: bars ≤ T
    API-->>UI: bars + indicator values
    Note over UI: render history, then apply buffered WS updates with t ≥ T
    WS-->>UI: candle {forming} / indicator ...
    WS-->>UI: candle {closed} ...
```

The client **buffers** WS updates received before the REST response arrives, then
applies them, discarding any with `t` before the last REST bar, except corrections
to bars it already shows. This avoids the classic "missing bar between history and
live" race.

A new subscription starts with the newest closed (or corrected) update and the newest
forming update the server has published, in publish order. The persister writes
closed bars at most 250 ms after they are published, so the store can lag the
stream by one bar at most, and the source may not have published the newest bar
yet; the history may then miss that bar, and this first update delivers it.

## 4. Capacity model (reference server)

| Quantity | Target | Basis |
|---|---|---|
| WS clients | ≥ 200 | NFR-PERF-04 |
| Subscriptions per client | ≤ 200 | Protocol limit |
| Forming updates per instrument | ≤ 10 per second after conflation (configurable throttle) | Smooth rendering; bandwidth |
| Outbound per client (worst case, 20 active charts) | ≈ 200 msg/s × ~200 B ≈ 40 KB/s | Fine on LAN and typical WAN |

Load-test scenarios are defined in [quality](14-quality.md).
