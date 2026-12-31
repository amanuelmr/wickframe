# 10 · Frontend Architecture

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | FR-CHART-*, NFR-PERF-01…03, NFR-UX-01…04 |
| **Decisions** | [ADR-0005](../adr/0005-chart-engine.md), [ADR-0012](../adr/0012-frontend-stack.md), [ADR-0010](../adr/0010-single-indicator-engine.md) |

## 1. Shape

A client-rendered single-page application (SPA), built by Vite into static
assets, embedded in the Go binary (`web/dist` via `embed.FS`) and served with
long-lived cache headers for hashed assets and `no-cache` for `index.html`. A path
that is not a file and has no extension, such as `/chart/{id}`, loads `index.html`;
under `/api/` it is a Problem Details 404 instead. There is no Node.js process at
runtime.

## 2. Source layout (`web/`)

```text
web/
├── index.html
├── package.json            # packageManager: pnpm@12.x, scripts
├── biome.json  tsconfig.json  vite.config.ts  playwright.config.ts
├── public/                 # static files copied as-is (icons, manifest)
└── src/
    ├── main.tsx            # bootstrap: providers, router, i18n
    ├── app/                # routes (TanStack Router file routes), layouts, error boundaries
    ├── features/           # vertical feature slices — UI + hooks + state per feature
    │   ├── chart/          # chart screen: toolbar, panes, legends, context menus
    │   ├── drawings/       # drawing toolbar & object tree (uses chart/drawings core)
    │   ├── indicators/     # indicator picker & settings (descriptor-driven forms)
    │   ├── watchlists/
    │   ├── alerts/         # alert editor, history, delivery status
    │   ├── sources/        # data source setup & status
    │   ├── settings/
    │   └── auth/
    ├── chart/              # framework-agnostic chart core (no React imports)
    │   ├── engine/         # ChartEngine interface + Lightweight Charts adapter (ONLY place importing it)
    │   ├── drawings/       # drawing tools: state machines, hit-testing, handles, serialisation
    │   └── model/          # series buffers, time/price math, tick-size formatting
    ├── realtime/           # WebSocket client: protocol v1, reconnect, subscriptions, buffering
    ├── api/                # generated OpenAPI types + thin fetch client + TanStack Query hooks
    ├── ui/                 # design system: shadcn/ui components (Base UI), tokens
    ├── i18n/               # i18next setup + locales/en/*.json
    ├── lib/                # small shared utilities (no feature logic)
    └── test/               # test utilities, MSW handlers, fixtures
```

**Import rules** (Biome `noRestrictedImports` plus a dependency-cruiser-style
check in CI):

* `chart/*` and `realtime/*` never import React or `features/*`. They are plain
  TypeScript, unit-testable without a DOM where possible.
* `features/*` may import `chart`, `realtime`, `api`, `ui`, `lib`, `i18n`, but
  **not other features' internals**. Each feature exposes an `index.ts`.
* Only `chart/engine/` imports `lightweight-charts`.

## 3. State model

| State | Lives in | Why |
|---|---|---|
| Chart state that belongs in the URL: layout ID, active instrument, timeframe, chart type, volume, indicators (a JSON list of `{id, params}`) | **Router search params** (typed) | Shareable, bookmarkable, back/forward works |
| Server data: layouts, alerts, watchlists, descriptors, instrument search | **TanStack Query** cache | Caching, retries, invalidation, optimistic updates |
| Live market data: candles, indicator values | **Chart core buffers** (outside React) | Ticks must not cause React renders |
| Low-rate live summaries: last price per watchlist row, connection status | **Zustand vanilla store**, updated at most once per animation frame | Cheap selective subscriptions |
| Ephemeral UI: open dialogs, active drawing tool | Component state or a small Zustand slice | Local |
| App settings of this browser: the watchlist panel open or closed, the watchlist it shows | **`localStorage`** | Not part of a layout; follows the browser, not the chart |

### 3.1 Real-time data path (hot path)

```mermaid
flowchart LR
    ws["WebSocket<br/>(realtime/)"] --> demux["Subscription demux<br/>(by sub id)"]
    demux --> buf["Series buffer<br/>(chart/model)"]
    buf --> eng["ChartEngine.update()<br/>(chart/engine)"]
    demux -- "rAF-throttled summary" --> z["Zustand store"]
    z --> rows["Watchlist rows,<br/>status badges (React)"]
```

* Incoming messages are parsed once, routed by `sub`, applied to the series
  buffer, and pushed to the engine with `update()` (the forming bar) or `append`
  (a new bar).
* The **REST/WS stitching** algorithm from
  [real-time §3](05-realtime.md#3-client-data-loading-sequence) lives in
  `realtime/`, with unit tests for every race.
* **Performance assertion:** E2E tests use the React Profiler API to assert that
  zero React commits are caused by candle ticks on the chart route.
* **Indicators** are listed on the candle subscription. Each `indicator` message is
  applied with its candle, for the newest bar only. History loads (after
  subscribing, a `backfilled`, or a correction of an older bar, which changes the
  indicator values after it) fetch each indicator's series with the candles, up
  to the same `lastClosedT`. Overlays draw on the price pane; an indicator with
  `pane: separate` gets a pane of its own with its `levels` and fixed `range`.
  `null` values are whitespace points, never 0. Each output is drawn as its
  `kind` says: a line, a dot per bar (Parabolic SAR), a column in the up or down
  colour of its sign (MACD's histogram), or a column in that of its candle
  (volume). An output with a `shift` is drawn that many bars from its own,
  counting bars, not time; Ichimoku's spans run past the newest bar, at the bar
  length, so the newest bar sits that far left of the right edge, and a view that
  reaches past it is still at the newest bar. The picker groups the catalogue by
  category, and the settings form shows a param's help text under it.
* **Scroll-back (FR-DATA-05).** When the view comes within 50 bars of the oldest
  bar shown, the chart loads the page before it: the candles and each indicator's
  series up to the same `to`, at the same time, following an indicator's own
  `nextTo` if its page ends short of the candles'. It follows `nextTo` until
  `historyComplete`, through short or empty pages too. One load runs at a time: a
  reload of the newest bars pauses it, and a symbol or timeframe switch aborts it.
  The chart keeps the bars it shows, so a page adds only bars older than the
  oldest, after any live updates and corrections that arrived during the load, and
  the view moves by the bars added so what the user looks at stays put. A reload
  keeps the older bars when its page reaches them, or when it is empty. After an
  outage longer than a page it replaces them all, indicators too, so no bars are
  cut out unseen, and scroll-back goes on from the new page. Loading stops at 20,000 bars (NFR-PERF-02) rather than
  drop any, and the chart says so.
* **Chart types and volume (FR-CHART-01).** Candles, OHLC bars, line and area; line
  and area draw the close in the ink colour. The choice is kept in the URL with the
  timeframe (`type`, left out for candles). Switching it replaces only the price
  series, with the same bars, view and price format, so nothing is reloaded. Volume is
  a histogram on its own scale in the bottom fifth of the price pane, each bar in the
  muted up or down colour of its candle; it is on unless the URL says `volume=false`.
  While a Volume indicator draws it in a pane of its own, the price pane's volume is
  hidden and its checkbox is disabled, so volume is not drawn twice.
* **Readout and price format (FR-CHART-02).** The top left of the price pane reads
  out O, H, L, C, the change and change % from the previous close, and the volume
  (shortened, as 1.23K), for the bar under the crosshair, or the newest bar when the
  crosshair is off the chart; below that, each overlay indicator's values in its line's
  colour. An indicator in a pane of its own, such as RSI, reads out the same way at the
  top left of that pane.
  The engine reports the readout on every crosshair move and data change, and the
  chart writes it into the DOM, not through React, since it changes on every tick.
  Values use tabular figures and only ever widen, so the readout does not jump.
  Prices on the axis, price line and readout, and indicators without a fixed range,
  take their decimals from the instrument's `tickSize` (0.01 → 2, 0.5 → 1) and are
  formatted by the same function, so all three group thousands alike; an
  indicator with a fixed range, such as RSI, shows two. The scroll-back marker sits
  under the readout.
* **Unrecoverable gaps (FR-DATA-08).** A candles page lists the unrecoverable gaps
  from its first bar on. Where one starts between two bars shown, the chart takes one
  empty slot for it (bars are spaced by index, so the bars either side would otherwise
  look like neighbours) and marks it with a full-height band in `--chart-gap`, on a
  scale of its own so the price range does not change. Lightweight Charts joins a
  line's points across whitespace, so the last point before the gap draws the segment
  over it in transparent, for the price line, the area fill and every indicator line.
  On the band, and on the bar either side, the readout says what is missing ("No data
  from Kraken · 7 Nov 07:00–21:00 UTC"). The indicators start over after the gap
  (06 §3.1), so they show no values during their warm-up. A gap before the oldest bar
  shown is drawn once scroll-back loads a bar before it. A period without trades is
  not a gap.
* **Stale and disconnected (FR-CHART-14).** Under the readout, a status in the
  warning colour with an icon says why the chart may not show the market as it is now,
  with the time of the last update in UTC: the socket is reconnecting ("Reconnecting to
  the server"), the source's stream of the series is (a `status` of `disconnected`,
  "Source reconnecting", which a state the client does not know also shows), its source
  is disabled or deleted (`disabled`, "Source disabled"), or the newest bar opened more than two bars ago plus the
  source's delay from its `freshness` in `/api/v1/sources` ("No new data"; never for
  end-of-day data). The price line is dimmed meanwhile. The chart checks once a second,
  and on every status change, so the status clears by itself. A market without trades
  for two bars also reads as no new data.

## 4. Drawing tools subsystem (`chart/drawings`)

* The tools are trend line, ray, horizontal and vertical line, rectangle, Fibonacci
  retracement and text label (FR-CHART-05), and parallel channel, Fibonacci
  extension, long/short position, price range and date range (FR-CHART-06). One
  **state machine** works them all (`chart/drawings/layer.ts`), independent of the
  renderer: idle → placing a tool's anchors (two; one for the horizontal and vertical
  lines and text; three for the channel and extension) → selected →
  dragging the body or a handle. Escape cancels placing; Delete or Backspace deletes
  the selection; the arrow keys nudge it by one bar or one tick, ten with Shift. A
  locked drawing can be selected, to unlock or restyle it, but not moved or deleted;
  a hidden one is neither drawn nor hit until shown again.
* Geometry is computed in **(time, price)** space and converted to pixels through
  the engine's coordinate API at render time. Anchor times are whole ms.
* **Between bars.** An anchor time is mapped to a fractional index among the time
  scale's slots (the bars, and the slot an unrecoverable gap's band takes),
  interpolating between neighbouring slots inside the data (so weekends, gaps and a
  lower timeframe's times land between bars) and extrapolating by the bar interval
  before and after it. Lightweight Charts 5.3
  converts only whole bar indexes (`logicalToCoordinate` returns 0 for a fractional
  one, and `coordinateToLogical` rounds up), so the engine adapter interpolates
  between the two whole indexes around the position, in both directions. Without
  this, anchors between bars are drawn at the left edge and every click snaps to a
  bar ([spike](../spikes/drawing-layer.md)). An anchor before the loaded history is
  placed by extrapolating, and moves to its true place once scroll-back loads it.
* **Moving.** Dragging a body moves every anchor by the same time and price as the
  pointer, so a drawing keeps its time span across a gap or a weekend, which bars
  spaced by index would stretch; dragging a handle moves its anchor to the pointer.
* Lines are clipped to the pane, so anchors far outside the loaded bars draw only
  what is on screen.
* **Snapping ("magnet")** is on by default and held off with Alt (Option). An anchor
  placed or dragged moves to the open time of the nearest bar, and its price to that
  bar's open, high, low or close when one is within 12 CSS pixels
  (`chart/drawings/snap.ts`). An anchor in a gap or past the last bar is not moved.
  Anchors are never snapped as a side effect of the library's rounding.
* Rendering uses a Lightweight Charts **series primitive** on the price pane's last
  series, which a change of chart type does not replace, so drawings are drawn over
  every series and under the crosshair. A pane primitive would not do: 5.3 ignores its
  `zOrder` and draws it under the series. `hoveredSeriesOnTop` is off, so a hovered
  series is not drawn over them either. Hit-testing uses per-tool distance functions
  with a tolerance in CSS pixels: 8 for a handle and 6 for a body, 14 and 12 for
  touch; a handle wins over a body, and the topmost drawing wins.
* **Pointer handling.** The library pans and zooms on mouse and touch events, not
  pointer events. The drawing layer listens to pointer events in the capture phase.
  When it takes the pointer, it calls `preventDefault()` on `pointerdown` (which
  stops the compatibility mouse events) and turns the chart's pan and zoom off until
  `pointerup` (touch events are not stopped otherwise). The hover cursor is set
  through the primitive's hit test (`cursorStyle`), because the library overrides a
  cursor set on the container.
* **Autoscale.** Drawings are excluded from price autoscale, so a drawing can extend
  past the visible price range. Including them later goes through the primitive's
  `autoscaleInfo()`.
* **Colours** are the chart's ink or one of its six series colours, stored by token
  name so a drawing follows the theme; check-contrast holds each to 3:1 on the chart
  background in both themes. A text label is drawn with `fillText`, never as markup,
  and holds at most 500 characters. A retracement stores its levels in its style
  (0, 0.236, 0.382, 0.5, 0.618, 0.786 and 1 by default) and labels each with its price.
* **Three-anchor tools.** A parallel channel is the line through its first two
  anchors and its offset through the third, taken in pixels so the lines stay
  parallel on a log scale, with the middle line. A Fibonacci extension projects its
  first leg from the third anchor (levels 0, 0.618, 1, 1.272, 1.618, 2 and 2.618).
  A position stores entry, target and stop; it is placed with two clicks, the stop
  mirroring the target at the target's time, and is long when the target is above
  the entry. Its labels give the target and stop as a change from the entry in price
  and percent, and the risk/reward.
* **Measures.** A price range labels its change in price and percent; a date range
  labels its bars, its time span (the two largest of days, hours and minutes) and
  the change in percent from the close at its earlier anchor. Bars are counted among
  those loaded, and extrapolated by the bar interval outside them.
* Every change is applied at once and saved with debounced batch saves
  (`POST /drawings:batchUpdate`, 09 §2), using optimistic updates with version
  checks. A batch refused with 409 is applied again on top of the drawings as
  stored, which the 409 returns, and the chart says so. A change refused as invalid
  (422) is kept back and the rest of its batch is sent again; when the error does not
  locate the change, the batch is halved until it is alone. The refused drawing is
  marked with a warning sign and the chart names the refused field, until the drawing
  is edited (and sent again) or deleted; deleting one never stored sends nothing. A
  failed save is retried after 5 s, doubling to at most a minute.
  Undo (Ctrl/Cmd+Z) and redo (Shift+Ctrl/Cmd+Z) step through the last 100 creates,
  moves, edits and deletes on a chart. Each step is saved as any other change, so an
  undone delete is created again with the same id.
* **Alert lines** (FR-ALERT-11). The value thresholds of the chart's alerts on its
  instrument and timeframe show as dashed horizontal lines in the drawing layer, so
  they drag and undo as drawings do; they cannot be styled or deleted there. A drag
  or an undo saves the alert with `PUT` and `If-Match`, one at a time, so the next
  goes at the version the last stored. An alert on a drawing shows as its drawing.
* **Scales** (FR-CHART-10). Each pane, the price pane and each indicator's own, is
  linear, logarithmic or percent, saved in the layout (`scale` on the pane and on an
  indicator, linear when absent). Drawings, price lines and alert lines map prices
  through the price series, so they follow the scale. Lightweight Charts takes a
  percentage from each series' own first bar shown, so a pane in percent keeps each
  of its series whole instead of split into its newest bars and the rest (§7), or the
  two parts would be drawn from two bases.
* **Adjusted prices** (FR-DATA-12): each pane keeps an `adjust` in the layout, and
  the chart asks for its candles, indicator series and live indicators with it. It
  loads anew, with a new chart, when a page's `adjusted` token differs from the
  bars shown or a live bar reaches `adjustedUntil`, so bars adjusted for different
  corporate actions are never drawn together.
* **Data export** (FR-DATA-15) links to `GET /candles:export` for the visible range
  or every stored bar, as CSV or Parquet; the browser downloads the stream.
* **PNG export** (FR-CHART-12) is made in the browser: the library's screenshot of
  the panes and axes with the drawings, at the device pixel ratio, with the
  instrument, timeframe and time and the legend above it, and the source attribution
  (with its coverage, such as IEX-only) and the library's notice below it (ADR-0005).
  The file is named `SYMBOL-tf-YYYY-MM-DD.png`, dated in UTC.
* Drawings saved in one tab show in the other tabs of the layout without a reload: a
  save is announced on a `BroadcastChannel` per (layout, instrument), and the other
  tabs read the drawings again, keeping their own unsaved changes and the versions
  those were made to, so a clash is still a 409. Without `BroadcastChannel` a tab reads
  them again whenever it is shown.
* Drawings belong to a layout, and within it to an instrument: one store per
  (layout, instrument), so they carry over a change of timeframe. Save as copies
  them with the layout.
* Serialised format: `{tool, anchors: [{t, p}], style, text, v: <tool schema
  version>}`. It is engine-independent (ADR-0005).

## 5. Routing (initial)

| Route | Screen |
|---|---|
| `/` | Redirect to the default layout, carrying a link's `?symbol=&tf=…` |
| `/chart/$layoutId?symbol=&tf=` | Main charting workspace: a layout's chart, or with `symbol` the chart the URL names, in that layout |
| `/alerts` · `/alerts/$id` | Alert list and editor, history |
| `/watchlists` | Watchlist management (also a chart side panel) |
| `/settings/*` | Data sources, notification channels, account, API tokens, appearance. `/settings/sources` lists each source's name, connector, status in words (connected, connecting or error with when it retries, disabled), freshness, an enabled toggle and its last error; adds and edits a source with a form generated from its connector's settings schema, where a secret field shows "configured …1234" and replaces the value only when one is typed; tests a source inline, and asks before deleting one, again naming what uses it. Under the chart, the source's name is followed by the same status and freshness (FR-DATA-13) |
| `/admin/*` | Users, system status (server mode, admin role) |
| `/login` | Server mode authentication |

### 5.1 Layouts

* The URL is the chart shown; the layout is what is saved. Without `symbol` the
  route shows the layout's chart and writes it into the URL; with it, the URL's
  chart goes into the layout, but only once the chart has loaded or the user changes
  it, so a link to a chart that cannot be shown does not replace the layout's.
* Changes are saved by the layout's store in debounced `PATCH`es with `If-Match`
  (09 §5). On `412` the user's changes, the fields that differ from the version they
  were made to, are applied on top of the layout the `412` returns, and the chart
  says so, as drawings do on `409`. A change to the visible range alone goes on top
  without a notice: the last pan wins. The range is reported 2 s after a pan or zoom
  settles, and is left out at the newest bar so the chart follows new bars. A change
  refused as invalid is kept back until the next change, and a failed save is
  retried after 5 s, doubling to at most a minute.
* The menu by the symbol shows the layout's name, marked while changes are not
  acknowledged (pending, in flight, failed or refused), with "Saving…", "Saved" or
  "Not saved". It opens the other layouts, and saves, saves as, renames, makes the
  default and deletes, the last after a confirm that counts the drawings. One store
  per layout keeps unsaved changes across a switch to another.
* **Grids** (FR-CHART-09). A layout's `grid` (`1`, `2`, `3`, `4` or `2x2`) shows
  as many charts, one per entry of `panes`, each with its own instrument,
  timeframe and indicators. The URL is the active chart's; a click on another makes
  it active. `sync` shares the crosshair and the time range, through the chart
  under the pointer so they do not echo, and the symbol and the timeframe, written
  into every pane. Charts of one instrument share their drawings in the tab. On a
  `412` each chart's changes go on top of the layout as stored, so two tabs may
  each change a different chart.
* A layout whose instrument's source is not configured shows a notice and the
  symbol search instead of a chart; its drawings stay stored.
* Style per indicator (colour, width, visibility) is not in a layout yet: v2 of the
  doc adds an optional `style` to each indicator, which v1 layouts take as the
  defaults.

### 5.2 Watchlists

* The panel beside the chart is opened and closed by its toolbar button and by
  W, which is ignored with a modifier, while typing in a field and while a drawing
  tool is being placed. It shows the watchlist chosen in it; `/watchlists`
  creates, renames and deletes them, the last after a confirm.
* A row shows the last price at the instrument's tick size and the change and
  percentage change since 00:00 UTC: from the open of the instrument's first 1m
  bar that day (the 1D bar's open, 05 §2.4 `summary`) to the last price, with an
  explicit sign and the up and down colours. The change is "—" until the server
  knows the day's open. A row is stale by the chart's rules for 1m (§3.1), muted,
  with the reason in its tooltip; a row whose source is not configured says so and
  is not subscribed. Until its first live bar a row shows the price of a stored bar
  (05 `summary` `seed`), muted, with "Last trade at HH:MM UTC" in its tooltip.
* Only the rows on screen are subscribed, in one `summary` subscription. When
  they change, 250 ms after scrolling settles, the new set is subscribed before
  the old one is unsubscribed, so the instruments both hold keep streaming.
  Closing the panel unsubscribes.
* Click or Enter on a row charts its instrument in the same timeframe. Rows and
  named sections move by drag and drop or Alt+Up/Down, which moves a row past a
  section header into the next section and is announced in a live region.
* Every change shows at once and is saved with `PUT …/items` and `If-Match`; on
  `412` it is applied again on top of the watchlist the `412` returns. A refused
  change is reported and the watchlist read again.

## 6. Design system, accessibility, i18n

* **Tokens:** CSS custom properties (color, spacing, radius, typography, chart
  palette) defined once, with light and dark themes switched by a `data-theme`
  attribute and following `prefers-color-scheme` by default. The chart engine
  reads the same tokens, so the chart and UI themes always match.
* **Components:** shadcn/ui on Base UI. Accessible primitives (focus management,
  ARIA) come built in. Custom components must pass axe-core checks in Playwright.
* **Keyboard:** documented shortcuts (symbol search `/`, timeframe keys, drawing
  tool keys, `Esc` to cancel, `Delete` to remove the selection), all remappable
  later. A visible focus ring is required.
* **Chart accessibility:** an accessible data-table view of the visible bars and
  indicator values (toggle), a keyboard-driven crosshair, and live-region
  announcements for alert firings (NFR-UX-02).
* **i18n:** all strings go through i18next keys from M1. Number, date and currency
  formatting uses `Intl` with the user's locale. Prices use instrument
  tick-size precision.

## 7. Performance budgets

| Budget | Target | Enforced by |
|---|---|---|
| Initial JS for the chart route | ≤ 300 KB min+gzip | `vite build` size check in CI |
| Time to first candle paint (5k bars, 3 indicators, LAN) | ≤ 1.0 s p95 | Playwright performance test (NFR-PERF-01) |
| Pan/zoom frame rate (20k bars, 5 indicators) | ≥ 55 fps | Playwright trace analysis (NFR-PERF-02) |
| Memory after 1 h of streaming, 4-chart layout | No unbounded growth (< 10% after warm-up) | Soak test (nightly) |

Techniques: route-level code splitting; lazy-loaded heavy features (alert
editor, settings); series buffers in typed arrays (`Float64Array`) for large
histories; `requestAnimationFrame` batching. Each series is drawn as two
Lightweight Charts series, its newest 100 bars and the rest, as the library
rebuilds every point of a series on each update; live updates then rebuild at
most 100 points, and the rest once every 100 bars ([perf.md](../perf.md)).

## 8. Security (client side)

* **Content Security Policy** served by the backend on every response:
  `default-src 'self'`; `script-src 'self'` (no inline scripts, no `eval`);
  `style-src 'self'` plus the hash of the one stylesheet Lightweight Charts
  inserts for its attribution logo (no `'unsafe-inline'`); `connect-src 'self'`,
  which covers the WebSocket on the same origin; `img-src 'self' data:`;
  `base-uri 'none'`; `frame-ancestors 'none'`. Vite's build emits no inline
  scripts. Every e2e test fails on a policy violation in the console, so a
  chart library upgrade that changes the stylesheet shows up there.
* No `dangerouslySetInnerHTML`, enforced by a lint rule. User-provided strings
  (layout names, alert messages) are rendered as text only.
* No tokens in `localStorage`. Browser auth uses HttpOnly cookies only.
* Dependencies are checked by `pnpm audit` and Renovate
  ([ADR-0015](../adr/0015-supply-chain-and-release.md)).

## 9. Testing (summary; full strategy in [quality](14-quality.md))

| Layer | Tool | Focus |
|---|---|---|
| Unit | Vitest | `chart/model`, `chart/drawings` geometry and state machines, `realtime` stitching and reconnect |
| Component | Vitest + Testing Library | Forms (descriptor-driven indicator settings, alert editor) |
| API mocking | MSW | Deterministic UI tests without a backend |
| E2E | Playwright (Chromium, Firefox, WebKit) | Critical journeys against a real backend with a fake connector |
| Visual | Playwright screenshots | Chart rendering, drawings, themes (pixel-diff thresholds) |
| Accessibility | axe-core in Playwright | WCAG 2.2 AA rules on every route |
