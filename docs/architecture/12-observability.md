# 12 · Observability

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-OPS-03/06, NFR-REL-* |
| **Decisions** | [ADR-0013](../adr/0013-observability.md) |

## 1. Logging

* **API:** `log/slog` only. Loggers are passed by dependency injection (never a
  global logger in library code).
* **Format:** text on a TTY, JSON otherwise (`log.format: auto|text|json`).
  Levels: `debug`, `info` (default), `warn`, `error`.
* **Standard attributes:** `component`, `request_id`, `trace_id` (if tracing),
  `user_id` (if authenticated), `source` (for connector logs), `err`.
* **Rules:**
  1. Log an error **once**, at the boundary that handles it. Lower layers wrap
     errors with context (`fmt.Errorf("fetch klines %s: %w", sym, err)`).
  2. `info` is for state changes an operator cares about (startup, config summary,
     source connected or disconnected, migration applied). It is never per-tick or
     per-request. Per-request lines are access logs (sampled, configurable).
  3. Repeated identical warnings (for example a flapping source) are rate-limited,
     with a suppressed count.
  4. Secrets are redacted ([security §7](11-security.md#7-logging-and-privacy)).

## 2. Metrics

Prometheus exposition at `/metrics`; the namespace is `wickframe_`. It is served
on the main listener, or only on `server.admin.listen` when that is set, without
auth and whatever the `Host` header. Each process has its own registry.

**Conventions** ([Prometheus naming](https://prometheus.io/docs/practices/naming/)):
base units (`_seconds`, `_bytes`), `_total` for counters, low-cardinality labels
only. Instrument symbols, user IDs, alert IDs and raw paths are **never** labels.
An HTTP `route` is the matched route pattern, such as `GET /api/v1/layouts/{id}`, or
`unmatched`; a `method` outside the standard ones is `other`.

Implemented today: the runtime, HTTP and WebSocket rows (except
`wickframe_ws_lagging_clients`); `wickframe_source_state` and
`wickframe_catalogue_sync_duration_seconds` from market data; every metric in
[alerts §8](07-alerts.md#8-metrics); and `wickframe_db_errors_total` from
storage. The rest are planned. A WebSocket client closed for falling behind
counts as `code="1013"`, also when its writes timed out and it got no close
frame.

| Area | Metrics |
|---|---|
| Runtime | Go collector (goroutines, GC, memory), process collector, `wickframe_build_info{version,commit,go}` |
| HTTP | `wickframe_http_requests_total{route,method,code}`, `wickframe_http_request_duration_seconds{route,method}` |
| WebSocket | `wickframe_ws_clients`, `wickframe_ws_subscriptions`, `wickframe_ws_messages_sent_total{type}`, `wickframe_ws_disconnects_total{code}`, `wickframe_ws_lagging_clients` |
| Bus | `wickframe_bus_queue_depth{class,consumer}`, `wickframe_bus_stall_seconds_total{consumer}`, `wickframe_bus_conflated_total` |
| Market data | See [market data §10](04-market-data.md#10-metrics-subset) |
| Indicators | `wickframe_indicator_series_active`, `wickframe_indicator_update_duration_seconds`, `wickframe_indicator_cache_bytes` |
| Alerts and notify | See [alerts §8](07-alerts.md#8-metrics) |
| Storage | `wickframe_db_errors_total` (failed statements, not cancelled ones), `wickframe_db_query_duration_seconds{op}`, `wickframe_db_pool_*`, `wickframe_persister_batch_size`, `wickframe_migrations_applied` |
| Supervision | `wickframe_component_restarts_total{component}`, `wickframe_component_up{component}` |

## 3. Service level objectives (server mode, reference deployment)

| SLO | Objective | Indicator |
|---|---|---|
| Live data freshness | 99% of minutes per enabled source have ingest lag p95 < 2 s | `wickframe_candle_ingest_lag_seconds` |
| Alert evaluation | 99.9% of evaluations within 1 s of the update | `wickframe_alert_eval_lag_seconds` |
| Notification delivery | 99% delivered within 60 s (excluding receiver outages) | `wickframe_notification_delivery_seconds` |
| API availability | 99.9% of non-4xx requests succeed | HTTP metrics |

These are **design targets**. Self-hosted availability also depends on the
operator's infrastructure.

### 3.1 Dashboards and alerting rules

`deploy/observability/` holds a Prometheus config, its alerting rules
(`rules.yml`, unit-tested by `rules_test.yml` with `promtool test rules`) and
four Grafana dashboards: overview, market data and sources, alerts and
delivery, and WebSocket and HTTP. Both compose files start Prometheus and
Grafana, provisioned with them, under the `observability` profile:
`docker compose --profile observability up -d`, then Grafana on
`127.0.0.1:3000` and Prometheus on `127.0.0.1:9090`. CI checks the rules and
the dashboards' queries with promtool, that the compose stack scrapes and
loads them, and that every metric they use is one the server registers.

| Rule | Fires when | Severity |
|---|---|---|
| `WickframeDown` | Prometheus has not scraped the server for 5 min | critical |
| `WickframeRestarted` | the process started in the last 15 min | warning |
| `WickframeSourceDown` | a source is `connecting` or `error` for 5 min | warning |
| `WickframeOutboxBacklogGrowing` | deliveries are pending and the backlog has grown for 15 min | warning |
| `WickframeDeadLetters` | a delivery failed for good in the last hour | warning |
| `WickframeAlertEvaluationSlow` | alert evaluation lag p95 is over 1 s (NFR-PERF-05) for 10 min | warning |
| `WickframeWebSocketSlowConsumers` | more than one client a minute is closed with 1013, for 15 min | warning |
| `WickframeDatabaseErrors` | database statements have failed for 5 min | critical |

Routing the alerts (email, chat, paging) is the operator's Alertmanager.

## 4. Tracing (opt-in)

Configuring `telemetry.otlp.endpoint` enables OpenTelemetry tracing:

* Spans: inbound HTTP (route template), outbound source requests, DB queries
  (sampled), alert evaluation (with firing), notification delivery.
* Sampling: parent-based, 10% by default; errors always recorded (tail sampling is
  left to the collector).
* The resource attributes include `service.name=wickframe`,
  `service.version`, and `deployment.environment` (configurable).

## 5. Health endpoints

| Endpoint | Semantics | Failure means |
|---|---|---|
| `GET /livez` | The process event loop responds; no deadlock detected in the supervisor | Restart the process |
| `GET /readyz` | DB reachable, migrations at head, config valid, required roles started | Do not route traffic yet |
| `GET /api/v1/system/status` (authenticated) | Detailed component status: sources, jobs, outbox backlog, versions | Human and UI diagnostics |

Neither `/livez` nor `/readyz` depends on external data sources. A data-source
outage is degraded functionality, not unreadiness. Both answer from the moment the
server listens, outside `/api`, without auth and whatever the `Host` header (a
probe names the pod or container). `/readyz` answers 503 with `{"status":"starting"}`
until the database is migrated and every component runs, with
`{"status":"database: …"}` while the database does not answer, and with
`{"status":"shutting down"}` once shutdown begins. Today `/livez` answers whenever
the process serves HTTP; detecting a deadlocked supervisor is still to come.

**Shutdown** (NFR-REL-04), on SIGINT or SIGTERM, within 30 s: `/readyz` turns
unready, in-flight HTTP requests drain, WebSockets get close code 1001, then the
components stop in reverse order of starting (data sources, indicators, gaps, and
last the persister, which writes what it holds), and the database closes.
Requests get up to 25 s to drain; the components then get 5 s of their own, so
a slow request cannot cut the persister short. If they still have not stopped,
the server exits with an error and leaves the database to the operating system
rather than close it under them. A data source's catalogue sync stops when
shutdown begins.

## 6. `wickframe doctor`

A CLI diagnostic that checks the configuration, DB connectivity and schema version,
secret-key presence, clock skew (against the configured sources' server time where
available), outbound reachability of configured sources and notifiers, and file
permissions. It outputs a redacted report users can attach to bug reports.

## 7. No telemetry

Nothing leaves the machine unless the operator configures it (FR-OPS-06,
ADR-0013). The server connects only to the data sources the operator adds (and,
once they exist, the notifiers and OTLP endpoint they configure). An architecture test (`internal/archtest/urls_test.go`) holds every
`http(s)://` and `ws(s)://` URL in non-test Go code to an allowlist of hosts:
the built-in data sources' APIs, and links shown to the user but never fetched.
Adding a host means saying why in that list, where review sees it.
