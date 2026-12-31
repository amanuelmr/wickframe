# 14 · Quality Requirements and Test Strategy

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-12-31 |
| **Requirements** | NFR-MAINT-01/02, FR-IND-02, all NFR-PERF/REL |

## 1. Quality scenarios (arc42 §10)

Each scenario names a stimulus, an expected response, and how it is verified.

| ID | Quality | Scenario | Expected response | Verified by |
|---|---|---|---|---|
| QS1 | Correctness | A user adds RSI(14) on BTCUSDT 1h and creates an alert "RSI crosses above 70". | The chart value and the alert-evaluated value are identical for every bar; the alert fires on exactly the bar where the chart shows the cross. | Indicator path-equivalence tests; E2E "chart vs alert" test with a fake connector |
| QS2 | Correctness | A source sends a corrected closed candle (`rev` + 1). | The stored candle updates; indicators replay from a snapshot; the chart refreshes that bar; alerts re-evaluate it without double-firing. | Integration test with a scripted fake connector |
| QS3 | Reliability | Network loss for 10 minutes while 50 alerts are active. | On recovery: the gap is backfilled, missed bars are evaluated in order, firings are marked `late`, notifications are sent once each. | Nightly: 50 alerts through a 10-minute outage of the scripted fake connector, in simulated time |
| QS4 | Reliability | The process is killed (SIGKILL) mid-firing. | After restart, no duplicate events; pending outbox rows are delivered. | Nightly: the real binary killed mid-delivery and restarted, on SQLite and PostgreSQL |
| QS5 | Performance | 200 WS clients, 500 instruments, 10% of clients throttled to a slow consumption rate. | p95 added latency ≤ 100 ms for healthy clients; memory bounded; slow clients disconnected with 1013. | Nightly Go load tests: through the gateway for latency and 1013, and on the server in the 2-CPU, 4 GB container for memory ([perf](../perf.md)) |
| QS6 | Performance | Opening a layout with 5k bars and 3 indicators. | First candle paint ≤ 1.0 s p95. | Playwright performance test |
| QS7 | Operability | Upgrade from the previous minor version with a populated database. | Migrations apply; `storetest` passes; no data loss. | Upgrade test in the release pipeline |
| QS8 | Security | An unauthenticated request to another user's layout ID. | `404`; an audit entry if authenticated. | Generated authorisation test suite |
| QS9 | Security | A webhook URL resolving to `169.254.169.254`. | Connection refused before any bytes are sent; the user sees a clear error. | Unit test on the SSRF dialer |
| QS10 | Usability | A first-time user runs the binary. | A live BTC chart within 5 minutes, without any config. | Scripted onboarding E2E test |

### 1.1 Reliability requirements and their tests

| Requirement | Proved by |
|---|---|
| NFR-REL-01, no loss of acknowledged writes on a crash | `TestKilledMidFiringTheServerRestartsWithoutDuplicatesAndDeliversThePending_QS4` (nightly: a layout and alerts survive SIGKILL), `TestClosedBarsFromTheFakeConnectorAreStoredAcrossARestart` |
| NFR-REL-02, a disconnect detected within 30 s and recovered | `TestASilentStreamIsTreatedAsDisconnectedWithin30s_NFRREL02` (Binance, Kraken, Coinbase), `TestADeadStreamIsDetectedWithin30s_NFRREL02` (Alpaca), `TestStreamsReconnectWithTheSeriesInUse` |
| NFR-REL-03, at-least-once delivery with idempotency keys | `TestAFiringIsDeliveredToItsWebhookSigned` (a retry keeps its `webhook-id`) and the outbox contract tests in `storetest`, QS3 and QS4 above |
| NFR-REL-04, shutdown drains requests and flushes within 30 s | `TestARequestInFlightAtShutdownCompletesAndRunReturnsWithin30s_NFRREL04`, `TestTheComponentsStopAfterARequestOutlastsTheDrain`, `TestReadyzAnswers503ForTheShutdownDelayBeforeTheListenerCloses` |
| NFR-REL-05, a slow WebSocket client is disconnected without slowing others | `TestLoad_QS5_NFRPERF04` (nightly) |

## 2. Test pyramid

| Level | Scope | Tools | Runs |
|---|---|---|---|
| **Unit** | Pure functions and domain logic: aggregation, indicators, condition compiler, state machines, protocol codec | Go `testing` (+ `testing/synctest` for time and concurrency), `go-cmp`; Vitest | Every PR |
| **Property-based** | Aggregation laws, candle invariants, pagination stitching | `pgregory.net/rapid` | Every PR |
| **Fuzz** | Source message parsers, WS protocol decoder, condition expressions, CSV import | Go native fuzzing | 30 s per target on PR; longer nightly |
| **Contract** | Repository implementations (`storetest`, both dialects); connector conformance (`connectortest`) | Go + testcontainers-go (PostgreSQL) | Every PR |
| **Integration** | Module wiring through the bus with a **fake connector** (scriptable deterministic market) | Go | Every PR |
| **API** | Every OpenAPI operation: authZ matrix, validation, Problem Details shape | Go tests using the generated client | Every PR |
| **E2E** | Critical user journeys in real browsers against a real binary | Playwright (Chromium, Firefox, WebKit) | Every PR (Chromium); nightly (all) |
| **Chart interaction** | Drawing create, select, drag and delete; pan, zoom and price-scale changes with drawings on screen; touch | Playwright (Chromium, Firefox, WebKit; WebKit covers the macOS and Linux desktop webviews) | Every PR touching `chart/` (all three browsers) |
| **Visual regression** | Chart rendering, drawings, themes. Includes a trend line anchored inside a weekend gap, which catches a chart-library upgrade that breaks between-bars conversion ([spike](../spikes/drawing-layer.md)) | Playwright screenshots | Every PR (affected areas) |
| **Accessibility** | WCAG 2.2 AA automated checks | axe-core | Every PR |
| **Performance and load** | QS5, QS6, benchmarks; the M1 budgets, measured as [perf.md](../perf.md) describes | Go benchmarks + benchstat; load generator; Playwright traces | Nightly; release gate; the M1 budgets on every PR |
| **Chaos / recovery** | QS3, QS4 | Fault injection, process kill | Nightly |
| **Upgrade** | QS7 | Snapshot DBs from previous releases | Release pipeline |

### 2.1 The fake connector

`internal/marketdata/connector/fake` is a first-class connector driven by a script
(YAML or Go) describing instruments, bars, ticks, disconnects, corrections and rate
limit responses at given times. Running under `synctest` or a simulated clock, it
makes complex real-time scenarios **deterministic** and fast. It is also used for
demos and screenshots, and needs no network.

### 2.2 Recorded fixtures for real connectors

Real connectors are tested against HTTP and WebSocket fixtures
(`testdata/connectors/<name>/`) written in the source's exact wire format with
made-up values, because market data in the repo must be synthetic (§4). Each
fixture directory's README says which documentation the format follows. A nightly,
non-blocking **live smoke test** checks real public endpoints (crypto, no
keys) to detect upstream API changes early. Each connector's `TestLive` runs in the
live workflow (`.github/workflows/live-connectors.yml`), nightly and on pull requests
that touch the connector or the session calendar. Alpaca's uses a paper account's key
from the repository secrets and OANDA's a practice token; without them they skip.
Bybit's and OKX's need no key and run when `WICKFRAME_TEST_LIVE` is set; when the
source refuses the runner's country they skip and say so.

## 3. Coverage and quality gates

| Gate | Threshold |
|---|---|
| Go line coverage, domain packages (`marketdata`, `indicator`, `alert`, `notify`) | ≥ 80%, ratcheted (never decreases) |
| Go line coverage, overall | ≥ 60%, ratcheted |
| Frontend `chart/` and `realtime/` coverage | ≥ 80% |
| golangci-lint v2 | Zero issues (configured linters below) |
| Biome | Zero errors |
| govulncheck | No reachable vulnerabilities (or a documented exception with expiry) |
| Benchmarks | No regression > 20% without approval |
| Bundle size | Within budget ([frontend §7](10-frontend.md#7-performance-budgets)) |

**golangci-lint v2 linters** (initial set): `govet`, `staticcheck`, `errcheck`,
`ineffassign`, `unused`, `gosec`, `bodyclose`, `contextcheck`, `errorlint`,
`exhaustive`, `gocritic`, `misspell`, `nilerr`, `noctx`, `prealloc`, `revive`,
`rowserrcheck`, `sqlclosecheck`, `unconvert`, `unparam`, `wrapcheck` (domain
boundaries only), `forbidigo` (forbids `fmt.Print*`, the `log` package, and
`time.Now` outside `platform/clock`), and `depguard` (layering rules complementing
the architecture test). Formatters: `gofumpt`, `goimports`.

## 4. Test data policy

* No real credentials, ever, in fixtures (secret scanning enforces this).
* Market data in the repo is synthetic, or explicitly redistributable (ADR-0006
  rule 6), with provenance documented in each dataset's README.
* Time-dependent tests use the injected `Clock`. Tests never sleep on wall-clock
  time (use `synctest`).

## 5. Definition of "release-ready"

A release candidate passes: all PR gates; the nightly suites (load, chaos, all
browsers, fuzz without new crashers); the upgrade test from the previous minor
version; a manual exploratory checklist for new features; and updated docs and
changelog.

## 6. Milestone exit records

### M3, v0.5.0

| Exit criterion ([roadmap](../product/roadmap.md#m3--desktop-and-teams-v04v05)) | Met by | Test |
|---|---|---|
| Desktop smoke tests pass on 3 operating systems | #69 | [`scripts/desktop-smoke.sh`](../../scripts/desktop-smoke.sh), run by the `desktop` CI job on Linux, macOS and Windows: the app starts, its window signs in through the handoff, a chart loads, and it quits within the shutdown budget |
| WCAG 2.2 AA audit of all routes | #70 | [`web/e2e/a11y.spec.ts`](../../web/e2e/a11y.spec.ts) (axe on every route and state, both themes) and [`web/e2e/keyboard.spec.ts`](../../web/e2e/keyboard.spec.ts), in the `e2e` CI job; the criteria axe can't settle are in the [audit](../accessibility.md) |
| Multi-user authorisation matrix tests complete | #67 | [`internal/app/authz_matrix_test.go`](../../internal/app/authz_matrix_test.go): every registered operation against every principal and resource, and every WebSocket channel |
