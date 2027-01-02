# 09 · HTTP API Conventions

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-API-01…04, NFR-MAINT-05 |
| **Decisions** | [ADR-0007](../adr/0007-http-api-openapi-huma.md), [ADR-0014](../adr/0014-authentication.md) |

These conventions apply to every endpoint. They follow established public-API
practice (Google AIP, Microsoft REST API Guidelines, Zalando RESTful API
Guidelines) adapted to Wickframe.

## 1. Basics

* Base path: **`/api/v1`**. The UI is served from `/`; the OpenAPI document from
  `/api/v1/openapi.json`, plus an interactive reference at `/api/docs` (can be
  disabled).
* JSON only (`application/json; charset=utf-8`). Field names are **camelCase**.
  Enums are lower_snake_case strings.
* Timestamps: **integer Unix milliseconds** for market data (`t`), and **RFC 3339
  UTC strings** for resource metadata (`createdAt`). Both are documented per field.
* Numbers: prices and volumes are JSON numbers (IEEE-754 double). Identifiers are
  strings (UUIDv7, or instrument keys like `binance:BTCUSDT`).
* Absent and `null` differ: `null` means "explicitly no value" (for example a
  warm-up indicator value).

## 2. Resources (v1 overview)

| Area | Endpoints (summary) |
|---|---|
| System | `GET /system/info` (version, mode, features) · `GET /system/status` (sources, jobs) |
| Session | `GET /session` (the mode, whether first-run setup is required, and the signed-in user) · `POST /session` (sign in: a new session, so one planted earlier is worthless) · `DELETE /session` (sign out) · `PUT /session/password` (needs the current password; ends the user's other sessions) · `POST /setup` (the first admin, with the setup token the server logged). Server mode only; in personal mode `GET /session` says so and the rest are 404 |
| Tokens | `GET/POST /tokens` · `DELETE /tokens/{id}` (the signed-in user's API tokens; `POST` returns the secret, `wf_<id>_<secret>`, that once only). Session only, server mode only |
| Audit | `GET /audit?pageSize=&pageToken=` (the append-only security log, newest first: sign-ins, signing out, setup, password and role changes, users added, tokens made and revoked, source changes, candle and corporate action imports; never a secret). Admins only |
| Archive | `GET /export` (the caller's layouts with their drawings, and watchlists, as a versioned JSON archive: `format`, `version` (2 since alerts), `exportedAt`, `layouts`, `watchlists`, `alerts` with each one's settings and `enabled`, and `settings`, empty until it exists) · `POST /import` (adds an archive's contents with new IDs; a name in use gets " (2)"; validated before anything is stored; up to 100 MiB; a newer `version` is a 422) |
| Users | `GET/POST /users` · `PATCH /users/{id}` (the role, with `If-Match`; ends the user's sessions; the last admin cannot become a member). Admins only, server mode only |
| Data sources | `GET/POST /sources` (every source with its status: `connected`, `connecting` with `retryAt`, `error` with `lastError`, and with `retryAt` when its catalogue sync failed, or `disabled`; and its terms URL and freshness) · `GET/PATCH/DELETE /sources/{id}` (PATCH with `If-Match`; the connector and slug never change; DELETE is a 409 naming the watchlists and layouts that use the source unless `force=true`, and keeps its candles) · `POST /sources/{id}:test` (instrument discovery and one recent candle within 15 s: 502 naming the failed step, 504 on timeout) · `GET /connectors` (available connector types and settings schemas). Secret settings are write-only, sent in `credentials`; responses show `configured` and, for a long enough value, its last 4 characters |
| Instruments | `GET /instruments?query=&source=&kind=&pageSize=&pageToken=` (local catalogue only; `query` is a case-insensitive prefix of the symbol or display name) · `GET /instruments/{key}` · `GET /instruments/{key}/corporate-actions` (its splits and dividends by ex-date, fetched from its source when it provides them) · `POST /instruments/{key}/corporate-actions:import` (admins: `multipart/form-data` with a `file` of `ex_date,kind,value` rows that replaces them; a bad row is a 422 naming its line) |
| Candles | `GET /candles?instrument=&tf=&from=&to=&limit=` (`from` and `to` inclusive; the newest `limit` bars of the range, max 5,000, default 2,000; returns `bars` oldest first, `nextTo` for paging backwards, which a short or empty page may still have, `historyComplete` once no older bars exist, and `gaps`, the unrecoverable gaps from the first bar on; `adjust` is `raw`, the default, `split` or `split_div`, and an adjusted page carries `adjusted`, naming the corporate actions applied, and `adjustedUntil`, the next ex-date ([04 §9](04-market-data.md#9-corporate-actions-m3))) · `GET /candles:export?instrument=&tf=&from=&to=&format=csv\|parquet` (the stored raw bars, streamed oldest first as the Wickframe CSV or Parquet; more than `server.maxExportBars` is a 422) |
| Candle imports | `POST /candle-imports` (`multipart/form-data` with `file`, `instrument`, `tf` and `layout`: keeps the file and checks it, 201 with the import `checked` and its `report` of good and bad rows and first bars; a file that cannot be read is a 422; in server mode a body over `server.maxImportMB` is a 413) · `POST /candle-imports/{id}:start` (`{skipBad}`; 202, `queued`; a 409 unless `checked`; a 422 for a file with bad rows and no `skipBad`) · `GET /candle-imports/{id}` (`status`: `checked`, `queued`, `running`, `done` or `failed` with `error`; `written` bars so far) · `DELETE /candle-imports/{id}`. Admins only; one runs at a time; unstarted ones go after an hour ([import guide](../guide/importing.md)) |
| Indicators | `GET /indicators` (the catalogue: each descriptor with its `params` as an ordered list of `{id, title, schema}`, where `schema` is the param's JSON Schema) · `GET /indicators/{id}/series?instrument=&tf=&from=&to=&limit=&params=` (`params` is a JSON object such as `{"length":14}`, defaults where left out; ranges, paging and `adjust` as `/candles`; returns `points` of `{t, values}` with `null` values during warm-up; an invalid param is a 422 whose error `location` is `query.params.<param>`) · `POST /indicators:batchSeries` (planned). The catalogue ends with the caller's scripts, as `script:<id>` with the category `script` and, for one that stopped, `disabled`; another user's script is an unknown indicator |
| Scripts | `GET/POST /scripts` (oldest first, without their source; `POST` takes `{source}`, such as an imported `.star` file) · `POST /scripts:validate` (`{source}` compiled without saving, returned as a descriptor) · `GET/PUT/DELETE /scripts/{id}` (`PUT` replaces the source and needs `If-Match`; the new version starts enabled) · `GET /scripts/{id}/source` (the `.star` file, as an attachment). A compile error is a 422 whose error `location` is `body.source` and whose message starts with `line:column:`. Scripts are private to their owner ([ADR-0018](../adr/0018-user-script-engine.md)) |
| Layouts | `GET /layouts` (by name; the first read makes "Untitled" if the caller has none) · `POST /layouts` (`{id, name, doc, default?, copyDrawingsFrom?}`, with a client-made UUID; 409 for a name used, whatever its case) · `GET/PATCH/DELETE /layouts/{id}` (`PATCH` changes `name`, `doc`, which it replaces as a whole, or makes it the `default`; `DELETE` deletes its drawings too, makes the most recently changed other layout the default if it was, and refuses the last layout with 409). No `PUT` |
| Drawings | `GET /drawings?layout=&instrument=` (a layout's drawings on an instrument, by `z`, also for a source no longer configured) · `POST /drawings:batchUpdate` (`{layout, instrument, upserts, deletes}`: creates, updates and deletes a layout's drawings on one instrument, all or none, and returns its drawings there; each change names the `version` it was made to, 0 for a new drawing with a client-made UUID; a stale one fails the batch with 409, whose body also holds the drawings as stored in `items`) |
| Watchlists | `GET /watchlists` (by name, with each one's `items` count; the first read gives an owner with none a "Watchlist" holding BTC and ETH of the first source, or `fake:DEMO`) · `POST /watchlists` (`{id, name, sections?}`, with a client-made UUID; 409 for a name used, whatever its case) · `GET/PATCH/DELETE /watchlists/{id}` (`sections` is `[{name, items: [instrument key]}]`, the first unnamed and holding the rows above the first header; `PATCH` renames) · `PUT /watchlists/{id}/items` (`{sections}`, replacing them as a whole; 422 for an instrument twice in a section, or a section name used twice whatever its case, empty or over 80 characters). A key of a source no longer configured is kept |
| Alerts | `GET/POST /alerts` (newest first, cursor pages; `{name, instrument, tf, condition, policy, rearmSeconds?, expiresAt?, channels?, message?}`, `channels` being up to 10 of the caller's channel IDs (422 for another's) and `message` a template ([07-alerts §5](07-alerts.md#5-message-templates)), with `condition` as `{op, a, b?, upper?, percent?, bars?}` and operands `{kind: price \| indicator \| value, …}`; 422 with the field for an invalid one) · `GET/PUT/DELETE /alerts/{id}` (`PUT` needs `If-Match`, 428 without, 412 for another version; changing what it evaluates starts its evaluation over) · `POST /alerts/{id}:pause` · `POST /alerts/{id}:resume` (starts its evaluation over; 422 once expired) · `GET /alerts/{id}/events` (its firings, newest first, each with `barT`, `values` and `late`). Each answers with `status`: `active`, `paused` (also a `once` alert that fired) or `expired`. `PATCH` and `POST /alerts:validate` are planned |
| Channels | `GET /notification-channel-kinds` (each kind's settings, the secret ones marked) · `GET/POST /notification-channels` (`{kind, name, settings, secrets, enabled?}`; secrets are write-only, a channel lists only the names of those set; a webhook made without a `signingSecret` gets one, returned once as `signingSecret`) · `GET/PATCH/DELETE /notification-channels/{id}` (`PATCH` is a merge patch needing `If-Match`; a secret left out keeps its value, one set to `""` is removed; the kind cannot change) · `POST /notification-channels/{id}:test` (sends a test message once: `{ok, status?, error?}`) · `GET /notification-deliveries?status=&alert=` (deliveries to channels, newest first, cursor pages; optionally only one status or one alert's) · `GET /notification-deliveries/{id}` (with its attempts, oldest first) · `POST /notification-deliveries/{id}:retry` (a failed one only; same idempotency key). All need the `alerts` scope |
| Identity | `POST /auth/login` · `POST /auth/logout` · `GET /me` · `GET/POST /me/tokens` · `DELETE /me/tokens/{id}` · `GET/POST /users` (admin) · … |
| Data | `POST /me/export` · `POST /me/import` |
| Real-time | `GET /ws` (WebSocket upgrade; [protocol](05-realtime.md)) |

Custom methods use the `:verb` suffix (Google AIP-136 style) for actions that are
not CRUD.

## 3. Errors — RFC 9457 Problem Details

All errors use `application/problem+json`:

```json
{
  "type": "urn:wickframe:problem:validation-error",
  "title": "Request validation failed",
  "status": 422,
  "detail": "Alert condition does not compile",
  "instance": "/api/v1/alerts",
  "requestId": "01JD…",
  "errors": [
    { "location": "body.condition.expression", "message": "unknown function 'rsii'", "value": "rsii(14) > 70" }
  ]
}
```

| Status | When |
|---|---|
| 400 | Malformed request (bad JSON, wrong types) |
| 401 | Not authenticated |
| 403 | Authenticated but not allowed (scope or role) |
| 404 | Not found, **or not visible to the caller** (never reveal existence across tenants) |
| 409 | Version conflict or uniqueness conflict |
| 412 | `If-Match` precondition failed |
| 428 | `If-Match` missing where it is required |
| 422 | Semantically invalid (validation) |
| 429 | Rate limited (with `Retry-After`) |
| 500 | Unexpected error (no internals leaked; correlated via `requestId`) |
| 502 / 503 / 504 | Upstream data-source failure, overload or timeout (`type` says which source failed, without exposing credentials) |

| `type` | Status |
|---|---|
| `urn:wickframe:problem:bad-request` | 400 |
| `urn:wickframe:problem:not-found` | 404 |
| `urn:wickframe:problem:conflict` | 409 |
| `urn:wickframe:problem:validation-error` | 422 |
| `urn:wickframe:problem:internal-error` | 500 |
| `urn:wickframe:problem:misdirected-request` | 421 (the `Host` header is not one of the server's names) |
| `urn:wickframe:problem:source-error` | 502 (`detail` names the source) |

Other statuses use `about:blank` until they get a type of their own.

The problem `type` values are stable, documented identifiers. Clients branch on
`type`, never on `title` or `detail`. They are URNs (`urn:wickframe:problem:<name>`)
so they don't depend on owning a domain. If the project later owns a stable docs
domain, resolvable URLs can be introduced in a new API major version.

## 4. Pagination, filtering, sorting

* **Cursor pagination** for collections: `?pageSize=` (default 50, max 500) and
  `?pageToken=`. The response has `items` and `nextPageToken` (absent at the end).
  Tokens are opaque (base64url of an encrypted cursor) and expire after 24 h.
* Candles are **range-paged by time** instead (`from`, `to`, `limit`), because
  their natural order is time.
* Filtering uses explicit, documented query parameters per resource. There is no
  generic query language in v1.
* Sorting: `?orderBy=updatedAt desc`, only on documented fields.

## 5. Concurrency and idempotency

* Mutable documents carry `version` (integer) and an `ETag: "<version>"`.
  `PUT`/`PATCH` require `If-Match`, `428` without it; a mismatch → `412`, whose
  body holds the document as stored (a layout's in `layout`, a watchlist's in
  `watchlist`), so clients merge
  without reading it again.
* `POST` creating resources will accept an **`Idempotency-Key`** header (UUID): the
  server stores the key with the response for 24 h, per user, and replays the
  stored response on retry, and a different body with the same key → `422`. Not
  built yet: layouts, drawings and watchlists take a client-made UUID instead, so a retried
  create is refused with 409 rather than made twice.
* `PATCH` uses **JSON Merge Patch** (RFC 7396) with
  `Content-Type: application/merge-patch+json`.

## 6. Authentication and authorisation

* Browser: session cookie (ADR-0014). State-changing requests are protected by
  `http.CrossOriginProtection` (Fetch metadata and `Origin` checks).
* Programs: `Authorization: Bearer wf_…` API tokens with scopes:

  | Scope | Grants |
  |---|---|
  | `read` | All GET endpoints for own resources and market data |
  | `write` | Create, update and delete own workspace resources |
  | `alerts` | Manage own alerts and channels |
  | `admin` | User management, sources, system settings (admin users only) |

  An operation's scope follows from its access: the alerts operations need
  `alerts`, an admin's operation `admin`, a `GET` `read`, and any other method
  `write`. A token never
  calls the operations that manage tokens, sign out or change the password,
  which need a session, so a leaked token cannot mint others. A token's `admin`
  scope grants nothing once its user is no longer an admin. The WebSocket takes
  a token with `read`.

* Authorisation is enforced in the **service layer** (owner checks), not only in
  handlers, so every entry point (HTTP, WS, CLI) is covered.

## 7. Rate limiting

* Per principal (user or token) and per IP for unauthenticated endpoints:
  token-bucket limits, with stricter limits on `/auth/*` (credential stuffing
  protection).
* Responses include the `RateLimit-Policy` and `RateLimit` headers (IETF HTTPAPI
  draft), plus `Retry-After` on `429`.
* Market-data endpoints are additionally protected by the source limiter. A
  request needing source data that would exceed the source budget returns `503`
  with `Retry-After`, rather than queueing forever.

## 8. Versioning and deprecation

* The major version is in the path (`/api/v1`). Additive changes (new endpoints,
  optional fields, new enum values) do not change it. **Clients must tolerate
  unknown fields and enum values.**
* Breaking changes → `/api/v2`, served in parallel with `v1` for at least one
  minor release.
* Deprecated operations send `Deprecation` (RFC 9745) and `Sunset` (RFC 8594)
  headers, and are marked `deprecated: true` in OpenAPI.
* CI diffs the OpenAPI document against the last release and fails on undeclared
  breaking changes ([ADR-0007](../adr/0007-http-api-openapi-huma.md)).

## 9. Observability hooks

* Every response includes `X-Request-Id` (generated if the client did not send
  one; validated format). If tracing is enabled, the W3C `traceparent` header is
  honoured.
* Access logs include method, route template (not the raw path, to bound
  cardinality), status, duration, bytes, principal ID and request ID.

## 10. Outbound events (webhooks)

Wickframe posts events to webhook channels (FR-API-04). Every delivery goes
through the alerts outbox: the same retries, attempts history, Standard Webhooks
signature and SSRF-safe client ([07-alerts §3, §6, §7](07-alerts.md#3-transactional-outbox)),
and it is listed in `GET /notification-deliveries` with its `type`.

| Type | Sent to | When |
|---|---|---|
| `alert.fired` | the channels the alert names, of its owner | the alert fires |
| `source.down` | every enabled webhook whose `events` setting names it | an enabled source fails, or its streams keep failing (`connecting` with an error) |
| `source.up` | likewise | a source that was down has stayed `connected` for a minute |

* **alert.fired is not a subscription.** An alert already names its channels,
  so a webhook among them gets the event; a second, event-level subscription
  would deliver it twice or need deduplication between the two.
* **Source events are the install's.** A webhook subscribes with its `events`
  setting, such as `source.down,source.up`. Only an admin may set or change it
  (403 otherwise), as sources are shared; personal mode's owner is an admin. A
  member's existing subscription keeps working, since source state is not
  secret.
* Source states are sampled every 15 seconds, so a stream that reconnects in
  between sends nothing; a source failing at startup sends `source.down`. A
  source disabled or deleted while down sends nothing more. An outage sends one
  `source.down`, and `source.up` waits for a minute connected without a break,
  so a flapping source sends one pair per outage, not one per sample.
* Other events were left out: gap detection and backfill are already in the
  source status and the chart, and the audit log is read through `GET /audit`.
  New types are additive (§8).

The body is JSON with `type`, `version` (1) and `id` (the `webhook-id`, the same
on every retry); its schema is
[`docs/public/schemas/webhook-event-v1.json`](/schemas/webhook-event-v1.json). A source event also
has `occurredAt` and `source` (`slug`, `name`, `connector`, `state`, and `error`
when down). A change to a type's fields that is not additive bumps its
`version`.
