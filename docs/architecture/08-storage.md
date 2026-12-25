# 08 · Storage

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-DATA-05/08/15, FR-OPS-02/04, NFR-PERF-07, NFR-REL-01 |
| **Decisions** | [ADR-0004](../adr/0004-storage-sqlite-and-postgresql.md) |

## 1. Logical schema

Types are logical: `uuid` = UUIDv7 (SQLite `BLOB(16)`, PostgreSQL `uuid`); `ms` =
`BIGINT` Unix milliseconds UTC; `json` = SQLite `TEXT`, PostgreSQL `jsonb`;
`enc` = a sealed secret, `TEXT` in the form `v1:<keyID>:<nonce>:<ciphertext>` (see [security](11-security.md#5-secrets-at-rest)).

### 1.1 Market data (module: marketdata)

| Table | Columns | Keys and indexes |
|---|---|---|
| `data_sources` | `id uuid`, `connector text`, `name text`, `slug text`, `settings json`, `credentials enc NULL` (the connector's secret settings, sealed for the row; 11 §5), `enabled bool`, `version int` (optimistic concurrency), `created_at ms`, `updated_at ms` | PK `id`; UNIQUE `slug` |
| `source_slugs` | `slug text`, `connector text`: every slug a source has had, kept after the source is deleted | PK `slug` |
| `instruments` | `id int`, `source text` (the source's slug, the part of an instrument key before `:`; not a reference to `data_sources`, as a deleted source's instruments, candles and keys stay), `symbol text`, `display text`, `kind text`, `base text`, `quote text`, `tick_size double`, `lot_size double`, `session text`, `timezone text`, `status text`, `meta json`, `updated_at ms` | PK `id`; UNIQUE `(source, symbol)`; index on `display` for search |
| `candles` | `instrument_id int`, `tf smallint`, `t ms`, `o`, `h`, `l`, `c`, `v double`, `qv double NULL`, `n int NULL`, `rev smallint`, `derived bool`, `imported bool` (from a user's file, never replaced by a source's bar: 04 §6.1) | **PK `(instrument_id, tf, t)`**; SQLite `WITHOUT ROWID` |
| `candle_coverage` | `instrument_id`, `tf`, `from_t ms`, `to_t ms` | PK `(instrument_id, tf, from_t)`; non-overlapping ranges known complete |
| `candle_gaps` | `id uuid`, `instrument_id`, `tf`, `from_t`, `to_t`, `reason text`, `status text`, `updated_at ms` | index `(instrument_id, tf, status)` |
| `corporate_actions` (M3) | `instrument_id`, `t ms`, `kind text`, `ratio double NULL`, `amount double NULL` | PK `(instrument_id, t, kind)` |

### 1.2 Workspace

| Table | Columns | Keys |
|---|---|---|
| `layouts` | `id uuid`, `owner_id uuid`, `name text`, `name_key text` (the name in lower case), `doc json`, `schema_version int`, `is_default bool`, `created_at`, `updated_at`, `version int` (optimistic concurrency) | PK `id`; UNIQUE `(owner_id, name_key)`; UNIQUE `(owner_id)` where `is_default`; index `(owner_id, updated_at)` |
| `drawings` | `id uuid`, `layout_id uuid` (NULL only for drawings saved before layouts, which migration 6 moves into one), `owner_id uuid`, `instrument_key text`, `tool text`, `anchors json`, `style json`, `text text`, `v int` (anchors and style schema version), `z int`, `locked bool`, `hidden bool`, `updated_at`, `version int` | PK `id`; index `(layout_id, instrument_key)` |
| `watchlists` | `id uuid`, `owner_id uuid`, `name text`, `name_key text`, `created_at`, `updated_at`, `version int` | PK `id`; UNIQUE `(owner_id, name_key)` |
| `watchlist_items` | `watchlist_id uuid`, `position int`, `section text` (`''` above the first header), `instrument_key text` (NULL for a section's header row) | PK `(watchlist_id, position)`; UNIQUE `(watchlist_id, section, instrument_key)` |
| `preferences` | `owner_id uuid`, `doc json`, `updated_at` | PK `owner_id` |

`PUT /watchlists/{id}/items` replaces a watchlist's rows as a whole, so `position` is
the row's index. A per-row `PATCH`, if it comes, can move to fractional indexes with a
migration.

`owner_id` is a user's ID. In personal mode it is a fixed UUID for the single
implicit owner (03 §5), whose `users` row the migration seeds; in server mode,
first-run setup makes that row the first admin, who keeps what was made in
personal mode.

A layout's `doc` is `{panes: [{instrument, tf, type, volume, indicators: [{id,
params}], range?: {from, to}}]}` with one pane until grids exist; `range` is the
visible time range, absent to follow the newest bars. Its schema version is
`schema_version`, and a server reading a newer one refuses it rather than guess. An
owner always has a layout: the first read makes "Untitled", on the first configured
source's first instrument (fake:DEMO when the fake source is on), as the default.
Theme and colours are preferences, not part of a layout.

### 1.3 Alerts and notifications

| Table | Columns | Keys |
|---|---|---|
| `alerts` | `id`, `owner_id`, `name`, `instrument_key text`, `tf`, `condition json`, `policy text`, `rearm_ms int`, `expires_at ms` (0 for never), `enabled bool`, `version int`, `generation int` ([07-alerts §2.2](07-alerts.md#22-state-persistence)), `message text` (its template, '' for the default), timestamps | PK; index `(owner_id, id)`; index `(instrument_key, tf) WHERE enabled` |
| `alert_channels` | `alert_id`, `channel_id` | PK `(alert_id, channel_id)` |
| `alert_state` | `alert_id`, `state json` ([07-alerts §2.2](07-alerts.md#22-state-persistence)), `updated_at` | PK `alert_id` |
| `alert_events` | `id uuid`, `alert_id`, `bar_t ms`, `fired_at ms`, `vals json`, `late bool` | PK; index `(alert_id, id)` |
| `notification_channels` | `id`, `owner_id`, `kind`, `name`, `settings json`, `secrets enc` ('' for none), `enabled`, `problem text` ('' for none), `version int`, timestamps | PK; index `(owner_id, id)` |
| `notification_outbox` | `id uuid`, `event_id`, `channel_id` (NULL for the app itself), `idempotency_key text`, `status text`, `attempts int`, `next_attempt_at ms`, `last_error text NULL`, timestamps | PK; UNIQUE `idempotency_key`; index `(status, next_attempt_at)` |
| `notification_attempts` | `id`, `outbox_id`, `at ms`, `duration_ms int`, `result text`, `http_status int NULL`, `error text NULL` | PK; index `(outbox_id, id)` |

### 1.4 Identity and audit

| Table | Columns | Keys |
|---|---|---|
| `users` | `id`, `username text`, `username_key text` (the username lower-cased; usernames are ASCII), `role text`, `status text` (`active`, or `setup` for the personal owner until first-run setup claims it), `epoch` (raised to end every session of the user), `version`, timestamps | PK; UNIQUE `username_key` |
| `password_credentials` | `user_id`, `hash text` (PHC string with Argon2id params), `failures`, `locked_until` (the lockout), `updated_at` | PK `user_id` |
| `webauthn_credentials`, `totp_secrets`, `oidc_links` | per [ADR-0014](../adr/0014-authentication.md) | |
| `sessions` | the scs store schema (`token`, `data`, `expiry`) | PK `token`; index `expiry` |
| `api_tokens` | `id`, `user_id`, `name`, `hash bytea` (SHA-256 of the secret, never the secret), `scopes text` (comma-separated), `expires_at`, `last_used_at` (to the minute), `created_at`, `revoked_at` (0 for never, in each time) | PK; UNIQUE `hash`; index `(user_id, created_at)` |
| `audit_log` | `id uuid`, `at ms`, `actor_id uuid NULL`, `action text`, `target text`, `ip text`, `user_agent text`, `outcome text`, `detail json` (strings only; never a secret) | PK; index `(at)`; **append-only**: the repository has no update or delete, and triggers refuse `UPDATE` and `DELETE` in both dialects, and `TRUNCATE` in PostgreSQL |

## 2. Candle storage

### 2.1 Sizing

A candle row is ~70 bytes of data plus index overhead. With the clustered primary
key (`WITHOUT ROWID` in SQLite, B-tree PK in PostgreSQL), budget about **110 bytes
per row**.

| Timeframe | Rows per instrument per year | Size per instrument per year |
|---|---|---|
| 1m | 525,600 | ~58 MB |
| 5m | 105,120 | ~12 MB |
| 1h | 8,760 | ~1 MB |
| 1D | 365 | negligible |

### 2.2 Retention (configurable)

| Timeframe | Default retention |
|---|---|
| `1m`, `3m` | 365 days |
| `5m`–`30m` | 5 years |
| `≥ 1h` | unlimited |

A daily maintenance job deletes expired rows in small batches. Persisted derived
timeframes remain, so long-range charts stay available after 1m data expires.
Coverage ranges are trimmed accordingly.

### 2.3 PostgreSQL scaling options

* **Baseline:** declarative **range partitioning by month** on `t`, for `tf` ≤ 30m
  (`candles_intraday`, partitioned), and a non-partitioned table for higher
  timeframes, behind a view or the repository. Retention drops whole partitions:
  instant, with no vacuum debt.
* **Optional TimescaleDB:** if the extension is detected at startup and
  `storage.timescale.enabled` is true, the intraday table becomes a hypertable.
  Columnstore compression and retention policies are used **only if the
  Timescale-License edition is present**. The Apache-2.0 edition lacks
  compression, continuous-aggregate refresh and retention policies, so Wickframe
  falls back to its own retention job. This is detected at runtime; it is never
  assumed.

## 3. Migrations

* Tool: `pressly/goose` v3, SQL migrations embedded in the binary:
  `migrations/sqlite/NNNNN_<name>.sql` and `migrations/postgres/NNNNN_<name>.sql`,
  with the **same numbers and names** in both directories (checked in CI).
* Startup: acquire a migration lock (PostgreSQL advisory lock; SQLite exclusive
  transaction) → apply pending migrations → release. With `database.migrate: false`
  nothing is applied. Either way, the server then refuses to start, saying why, if
  the schema is behind the binary's newest migration (pending migrations) or ahead
  of it (a newer Wickframe migrated the database).
* **Forward-only.** Migrations have only a `-- +goose Up` section, so nothing can
  roll back a production schema. During development, undo a migration by
  recreating the database.
* **Expand/contract** for breaking schema changes. Release N adds the new
  structure and writes both; release N+1 migrates reads; release N+2 removes the
  old structure. Today a rollback still needs the pre-upgrade backup, because
  startup refuses a newer schema (deployment §5). Planned: a compatibility marker
  on expand-only migrations, which would let N−1 run against N's schema.
* Large data migrations run as resumable background jobs, not inside the startup
  migration.
* A migration that needs code is a Go migration in `migrations/`, registered for
  both dialects under one number with no SQL file. Migration 6 is one: it moves
  each owner's drawings saved before layouts into a new default "Untitled" layout on
  the instrument of the most recently changed one.
* CI tests: migrate an empty DB and run `storetest` on both dialects. The upgrade
  test (QS7) starts the signed v0.1.0 release on a new database, on SQLite and on
  PostgreSQL 16 and 18, fills it through that release's API, then starts the
  current binary on it and checks that the data is intact and that the schema
  equals a new database's. It runs on pull requests that change the schema and
  gates every release.

## 4. Transactions and concurrency

* Each service method is one unit of work: `repo.WithTx(ctx, func(tx) error)`.
* Optimistic concurrency on user documents (`layouts`, `drawings`, `alerts`)
  through a `version` column. A conflicting change of a layout returns HTTP `412`
  with the layout as stored, and a conflicting drawing batch `409` with the drawings
  as stored (see [API](09-api.md#5-concurrency-and-idempotency)).
* SQLite: one writer connection (serialised writes, no `SQLITE_BUSY` storms), plus
  N reader connections in WAL mode; `busy_timeout = 5000`; `foreign_keys = ON`.
* PostgreSQL: `pgxpool` (default max connections = 4 × GOMAXPROCS, capped at 32);
  statement timeout 30 s by default; isolation `READ COMMITTED`, except where a
  repository documents otherwise.

## 5. Backup and restore (FR-OPS-04)

`wickframe backup [file]` writes one archive, a gzipped tar of the database's
files followed by `manifest.json`: the format, the Wickframe version, the schema
version, the driver, the creation time, whether market data is included, and
each file's size and SHA-256. Both commands take the server's configuration
(`--config`, `WICKFRAME_*`).

| Mode | `wickframe backup` | `wickframe restore <file>` |
|---|---|---|
| SQLite | An online, consistent snapshot with `VACUUM INTO`, while the server runs. | Copies the snapshot's pages into the database with SQLite's backup API, holding it in exclusive locking mode. |
| PostgreSQL | In-process, with no `pg_dump`: one `REPEATABLE READ` read-only transaction writes each table with binary `COPY TO`, in creation order. | In one transaction, so a failure leaves the database as it was: drops the old tables (with `--force`), migrates to the archive's schema, loads each table with binary `COPY FROM` and resets identity sequences. |

* After a restore, migrations run, so an archive from an older Wickframe restores
  into a newer one. An archive whose schema is newer than the binary's is
  refused, as are an archive from the other driver, any file whose checksum or
  size differs, and a file the manifest does not list.
* Restore refuses a database that a server is using. SQLite: any other open
  connection makes taking the exclusive lock fail. PostgreSQL: every server holds
  a shared advisory lock for its lifetime, and restore takes it exclusively.
* Restore refuses a non-empty database unless `--force` is given, which replaces
  every table.
* `--without-market-data` leaves out `candles`, `candle_coverage` and
  `candle_gaps`, which can be fetched again. Instruments are kept. This makes
  user-data backups small.
* The archive holds secrets only as stored, sealed with the secret key
  ([security §5](11-security.md)), and never the key itself. Back the key up
  separately: restored without it, data source credentials and channel secrets
  cannot be read and must be entered again.
* CI runs a restore drill on SQLite and on PostgreSQL 16 and 18: it seeds users,
  layouts, drawings, watchlists, alerts, a channel with a secret, an API token and
  candles through the API, backs up with and without market data, restores each
  into a new database, compares every table's rows, signs in on the restored
  database, and runs `storetest` on restored databases.

## 6. Data export (FR-DATA-15, FR-USER-08)

* User data export: a versioned JSON archive (`wickframe-export-v1.zip`) containing
  layouts, drawings, watchlists, alerts (without secrets) and preferences, with a
  JSON Schema for each file.
* Candles: CSV (documented columns) and Parquet (columnar, zstd; written with Apache
  arrow-go, [ADR-0020](../adr/0020-parquet-export-library.md)).
