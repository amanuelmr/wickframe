# 07 · Alert Engine and Notifications

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-ALERT-01…11, FR-API-04, NFR-PERF-05, NFR-REL-03 |
| **Decisions** | [ADR-0010](../adr/0010-single-indicator-engine.md), [ADR-0011](../adr/0011-scripting-engine.md), [ADR-0008](../adr/0008-realtime-transport.md) |

## 1. Guarantees

| # | Guarantee |
|---|---|
| A1 | In server mode, every enabled alert is evaluated on every relevant update, whether or not any browser is connected. |
| A2 | An alert fires **at most once per firing opportunity** (as defined by its trigger policy), including across restarts. No duplicate firings. |
| A3 | Every firing is **durably recorded before any notification is attempted** (transactional outbox). |
| A4 | Notifications are delivered **at least once**, with a stable idempotency key per (event, channel) so receivers can deduplicate. |
| A5 | Bars recovered by backfill after an outage are evaluated in order. Resulting firings are marked `late: true` with the original bar time. |
| A6 | Every failure (compile error, source down, delivery failure) is visible to the alert's owner in the UI and in the alert history. Nothing fails silently. |

## 2. Evaluation pipeline

```mermaid
flowchart LR
    bus{{"Bus: candle.* and gaps (lossless)"}} --> s1["Series worker<br/>(instrument, tf)"]
    bus --> s2["Series worker …"]
    s1 --> eval["Evaluate the conditions<br/>of the alerts on this series"]
    eval -- fire --> tx["DB transaction:<br/>alert_state + alert_events + outbox rows"]
    tx --> disp["Outbox dispatcher"]
    disp --> w["Delivery workers<br/>(per channel kind)"]
    w --> ext[("Webhook · SMTP · Telegram · Discord · ntfy")]
```

* **Workers:** each series (instrument, timeframe) with enabled alerts has one
  goroutine. It reads the series' updates and gap notices from lossless bus
  subscriptions into a bounded queue (256), and evaluates them in order, so there
  is no locking on alert state within a series and ordering is deterministic. A
  slow series holds back only itself; the bus ends a subscription that lags for
  5 s, and the worker then starts again from its stored state. A worker that fails
  (a failed commit, say) restarts with backoff up to 1 min, from stored state.
  A worker per series rather than hash shards keeps one series' work from
  queueing behind another's; idle series cost a blocked goroutine each.
* **Inputs per evaluation:** the candle event plus the indicator outputs required
  by the alerts on that series. These come from the shared indicator cache in the
  same process, so values are identical to what charts show (ADR-0010).
* **Raw prices:** alerts evaluate raw bars, never bars adjusted for splits or
  dividends (04-market-data §9). A threshold is a price that traded, an alert's
  state is not rewritten when an action takes effect, and bars since the last
  ex-date are the same raw or adjusted. The cost is that an indicator whose
  lookback spans a split sees the jump; the alert form says so on an adjusted
  chart.
* **Conditions:** structured conditions (operands: the price, an indicator
  output, a value) are validated at save time, with field details in the 422, and
  evaluated by a pure state machine: `(state, update, values) → (state', fire)`.
  Expressions (M3) will compile to the same evaluation. An indicator output drawn
  shifted from its bar (Ichimoku's spans) is refused. A move (`moves_up_pct`,
  `moves_down_pct`) compares the price with the close `bars` closed bars back, as
  "Moving Up %" does in other tools; its window is in bars, not time.
* **Drawings** (FR-ALERT-03): a condition may name a drawing of its layout and
  instrument, and the drawing then gives what the price is compared with. A
  horizontal line is a value; a trend line or ray is a `line` operand, the straight
  line through its two anchors, not ready before its first; a rectangle is a band
  between its low and high from its left edge on, for entering and leaving. The
  drawings API rewrites the conditions of the alerts on a drawing it saves, and
  deletes them with the drawing or its layout. A rewrite is an edit, so it bumps
  the alert's generation and starts its state over, and an evaluation in flight at
  the old generation is dropped. A rewrite that meets the user's own edit of the
  alert is tried again on the version stored, up to three times. As the drawing
  is saved before its alerts, a failed rewrite or a crash between the two can
  leave an alert on a shape no longer drawn: such an alert does not fire, as the
  engine checks the drawing before an alert on one fires, and a reconciliation
  pass puts it right, redrawing it or deleting it with its drawing. The pass runs
  at start for every enabled alert, and for the owner after a failed rewrite or a
  firing held back, again with backoff until it succeeds.

### 2.1 Trigger policies

| Policy | Evaluated on | Fires | Re-arms |
|---|---|---|---|
| `once` | every update | first time the condition is true | never (the alert disables itself) |
| `once_per_bar` | every update (forming and closed) | first true within a bar | at the next bar |
| `once_per_bar_close` | closed bars only | when true at bar close | each closed bar |
| `every_time` | every update | each time it becomes true (edge-triggered) | after `rearm_interval` (minimum 10 s; of bar time on late bars, evaluated in one go) and the condition going false |

Crossing semantics are defined in the
[domain model](03-domain-model.md#4-alert-concepts).

### 2.2 State persistence

`alert_state` stores, per alert, one JSON document: the last closed bar's time and
`rev`, the previous tick's and the last two closed bars' operand values (for
crossings and corrections), `armed`, whether the condition has been false since
the last firing, the last firing's time, and the bar it fired on. A change to what
an alert evaluates (instrument, timeframe, condition, policy), and resuming it,
start its state over.

* State updates and firings are written **in the same transaction**, and only
  for an alert that is still enabled and at the **generation** evaluated: the
  generation counts the times its evaluation started over (a change to what it
  evaluates, or a resume). What a commit holds for an alert since paused,
  deleted or started over is left out, and the rest committed. A change that
  keeps the generation, such as a rename, keeps the worker's state, which may be
  newer than the stored one; a series' new worker waits for its previous one to
  stop. After a crash, the engine reloads state and continues. Events at or before `last_eval_t`
  and `last_eval_rev` are ignored, which makes processing **idempotent** (A2).
* Forming-bar intermediate state is checkpointed at most every 5 s, or on firing.
  Crash recovery may re-evaluate a few forming ticks, which cannot double-fire
  because firing is recorded atomically with state.

### 2.3 Outages and restarts

* When a series' stream comes back after an outage with bars missing (its first
  closed bar is `resumed` and later than the bar after the last one evaluated),
  the worker holds that bar and what follows until that gap's notice (the one
  ending at the held bar) says it is backfilled or unrecoverable, or for at most
  2 min. It then evaluates the stored bars of the gap, in order, as `late`, then
  the held updates.
* If the hold ends without the notice, the worker keeps the alerts' states and
  closes from before the gap. When the notice comes, it evaluates the gap's bars
  from those states, in order, as `late`, storing only their firings, and none
  for a bar already stored and evaluated when the hold ended; a `once` alert
  that has fired since is skipped. A server restart before the notice
  loses that, and backfilled bars before the last evaluated bar that no kept
  state covers are logged as not evaluated (A6).
* After a restart, each worker first evaluates the stored closed bars since its
  alerts' last evaluated bar, as `late`, reading them 1,000 at a time.
* A forming tick for which an indicator has no value (its series has closed
  that bar already) changes no state.
* Forming ticks that arrive after a reconnect but before the source's first
  closed bar are evaluated live, before the gap's bars: the stream marks a series
  resumed only on a closed bar. They are real prices, and no bar can fire twice.

### 2.4 Degraded inputs

* If the source is disconnected, the alert shows `degraded` (from
  `source.status`). Evaluation resumes on recovered bars (A5).
* If a required indicator is still warming up, the condition evaluates to *not
  ready* (never true).
* If an instrument is delisted, the alert is disabled and its owner notified.

## 3. Transactional outbox

Firing writes, in one transaction:

1. An `alert_events` row (ID UUIDv7; fields: alert, bar `t`, operand values,
   `late`).
2. One `notification_outbox` row per enabled channel of the alert:
   `(id, event_id, channel_id, idempotency_key = event_id:channel_id,
   status = pending, attempts = 0, next_attempt_at = now)`, and one without a
   channel, key `event_id:app`, for the notification in the app itself, which
   the dispatcher marks delivered.

The **dispatcher** has 8 send slots. It polls every second for due outbox rows
and claims as many as it has free slots, at once again while every slot fills
(PostgreSQL: `SELECT … FOR UPDATE SKIP LOCKED`; SQLite: one `UPDATE …
RETURNING` in the single writer). Claiming counts the attempt and leases the row
for 2 min, longer than an attempt's 15 s timeout, so a row is claimed again only
if its dispatcher died. A slow receiver holds one slot for at most its timeout
and never delays the next claim. Each attempt is
stored in `notification_attempts` (result, HTTP status, duration and a truncated
error) with the row's new status, in one transaction. This decouples alert
evaluation from slow or failing external services.

### 3.1 Retry policy

| Attempt | Delay before attempt | Cumulative (approx.) |
|---|---|---|
| 1 | immediate | 0 |
| 2 | 10 s | 10 s |
| 3 | 30 s | 40 s |
| 4 | 2 min | 3 min |
| 5 | 10 min | 13 min |
| 6 | 30 min | 43 min |
| 7 | 1 h | 1 h 43 min |
| 8 | 3 h | 4 h 43 min |
| 9 | 6 h | 10 h 43 min |

Each delay has ±20% jitter. A `Retry-After` header from the receiver overrides the
schedule (capped at 6 h). After attempt 9 the row becomes `failed` (dead letter)
and is shown in the UI with a "retry now" action, which makes it due once more
with the same idempotency key. `4xx` responses other than `408` and `429`, an
SMTP `5xx` reply, a destination the SSRF policy blocks and a channel since deleted
are **not retried**: they are configuration errors, and the channel shows the
error as its problem until a delivery to it succeeds. SMTP `4xx` replies and
network errors are retried.

## 4. Notification channels

| Kind | Transport | Configuration (encrypted at rest) | Notes |
|---|---|---|---|
| `webhook` | HTTPS POST, JSON | URL, signing secret, custom headers | Signed per §6. SSRF protection per §7. |
| `email` | SMTP | Host, port, username, password, from, to | STARTTLS by default, or implicit TLS; plaintext only with `security: insecure`, which refuses a username, so a password never crosses the network in plaintext. A plain-text body; the subject is the alert's name, instrument and timeframe on one line. |
| `telegram` | Telegram Bot API `sendMessage` | Bot token, chat ID | Plain text, with no parse mode, so nothing in a message is markup; at most 4,096 characters. |
| `discord` | Discord webhook URL | Webhook URL | Message content of at most 2,000 characters; mentions disabled (`allowed_mentions: {parse: []}`). |
| `ntfy` | HTTP POST to an ntfy server | Server URL, topic, optional priority and token | The alert's name as the title, on one line; a link to the alerts page. |

Secret settings (passwords, tokens, the signing secret, the headers, a Discord
URL) are sealed with the secret key, bound to the channel's row, and never
returned or logged: the API lists only which are set, and errors are stripped of
URLs. Creating, changing and deleting a channel is recorded in the audit log
with the names of the secrets set. A channel can be sent a test message, once,
from the UI or `POST /notification-channels/{id}:test`.

Adding a channel = implementing `notify.Notifier`
([components §4.3](02-components.md#43-alert-and-notify-services)), plus
conformance tests with an HTTP test server.

## 5. Message templates

* Each alert has an optional message template, Go `text/template` with a fixed
  data model: `{{.Alert.Name}}`, `{{.Instrument}}`, `{{.Timeframe}}`,
  `{{.Price}}`, `{{.Values.rsi}}` (by operand: `price` and indicator outputs),
  `{{.Time}}` (the bar's), `{{.Late}}`, `{{.URL}}`. Without one, the message is
  `{{.Alert.Name}}: {{.Instrument}} {{.Timeframe}} at {{num .Price}}`, with
  "(late)" on a late firing.
* **Only whitelisted functions** are available: `num`, `fixed` (digits, value)
  and `utc` (a time). Templates have no access to the filesystem, environment or
  network. They are parsed when the alert is saved (a 422 with the error), at
  most 2,000 bytes, and may not use `range`, `define`, `block` or `template`, as
  a loop can run long without writing. Execution time is capped at 100 ms, and
  output at 4 KiB.
* **No markup is interpreted**: messages go to Telegram, email and ntfy as plain
  text, so user-controlled names can't inject markup, and to a webhook as a JSON
  string in the event. Header values (an email subject, an ntfy title) have
  control characters, CR and LF among them, removed.

## 6. Webhook signing

Webhook deliveries follow the **Standard Webhooks** convention, so receivers can
use existing verification libraries:

| Header | Value |
|---|---|
| `webhook-id` | The outbox idempotency key (stable across retries) |
| `webhook-timestamp` | Unix seconds at send time |
| `webhook-signature` | `v1,<base64(HMAC-SHA256(secret, "{id}.{timestamp}.{body}"))>`. Several space-separated values during secret rotation. |

* Secrets are generated by Wickframe (32 random bytes, shown once as `whsec_…`)
  when a webhook is made without one. Rotation with an overlap period is
  planned; the header format already allows several signatures.
* Receivers should reject timestamps more than 5 minutes off and deduplicate on
  `webhook-id` (documented, with examples in Go, Python and JavaScript).
* Body schema: a versioned JSON event, `type: "alert.fired"`, `version: 1`;
  webhooks also carry the install's own events, `source.down` and `source.up`
  ([09-api §10](09-api.md#10-outbound-events-webhooks), with a JSON Schema).

## 7. Outbound request safety (SSRF)

User-supplied URLs (webhooks, ntfy, OIDC discovery) are fetched by the server. In
**server mode**:

* Resolve DNS and **block** loopback, link-local (including cloud metadata
  `169.254.169.254`), private (RFC 1918, `fc00::/7`) and other non-public ranges,
  **after** resolution, on every connection attempt. This is done in a custom
  dialer, which also defeats DNS rebinding.
* Allow `https` only by default; `http` requires an explicit per-channel flag
  (`allowHTTP` on webhooks and ntfy).
* SMTP connections dial through the same check.
* Do not follow redirects across hosts; at most 3 redirects.
* Timeouts: connect 5 s, total 15 s. Response body read capped at 64 KiB.
* An operator allow-list (`notify.allowPrivateHosts`) permits specific internal
  targets (for example a LAN ntfy server).

In personal mode the block-list is relaxed for private ranges (RFC 1918, CGNAT,
`fc00::/7`), because a local user targeting their own LAN is legitimate.
Loopback and link-local still need the allow-list in both modes, and cloud
metadata addresses are blocked in every mode, even when allow-listed. The
allow-list is configuration, which no API exposes or changes.

## 8. Metrics

| Metric | Type | Labels |
|---|---|---|
| `wickframe_alerts_active` | gauge | — |
| `wickframe_alert_eval_duration_seconds` | histogram | — |
| `wickframe_alert_eval_lag_seconds` | histogram | — (update received by the engine → its evaluation stored) |
| `wickframe_alerts_fired_total` | counter | `policy`, `late` |
| `wickframe_notifications_total` | counter | `kind`, `result` (`ok`, `retry`, `failed`) |
| `wickframe_notification_delivery_seconds` | histogram | `kind` |
| `wickframe_outbox_pending` | gauge | — (read from the database at each scrape; outbox rows have no kind) |
| `wickframe_outbox_dead_letters` | gauge | — (deliveries that failed for good, until retried) |
