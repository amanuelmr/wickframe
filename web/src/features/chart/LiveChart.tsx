// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  type AlertPage,
  batchUpdateDrawings,
  type DrawingConflict,
  type GetCandlesTf,
  getExportCandlesUrl,
  getGetCandlesQueryOptions,
  getGetIndicatorSeriesQueryOptions,
  getListAlertsQueryKey,
  getListSourcesQueryKey,
  listDrawings,
  updateAlert,
  useGetInstrument,
  useListAlerts,
  useListIndicators,
  useListSources,
} from '../../api/generated/wickframe';
import type { Drawing } from '../../chart/drawings/drawing';
import type { DrawingLayer } from '../../chart/drawings/layer';
import {
  type Bar,
  type CandleChart,
  type ChartType,
  createCandleChart,
  type Gap,
  type IndicatorLines,
  type IndicatorPoint,
  type ScaleMode,
} from '../../chart/engine/candle-chart';
import { decimalsFromTick, formatPrice } from '../../lib/format';
import { type IndicatorSpec, type SourceState, sharedConnection } from '../../realtime/candles';
import { problemText } from '../auth/problem';
import { type ChartIndicator, indicatorKey, indicatorLabel } from '../indicators';
import { freshnessOf } from '../sources';
import { alertLines, movedAlert } from './alert-lines';
import { BarTable, type TableIndicator } from './BarTable';
import { ChartNotice, type Notice } from './ChartNotice';
import { DrawingToolbar } from './DrawingToolbar';
import { Conflict, DrawingStore, Invalid, type SaveState } from './drawing-store';
import { attachDrawings, type DrawingState } from './drawings';
import type { GridSync } from './grid-sync';
import { type ReadoutIndicator, readoutView } from './readout';
import { attributionText } from './SourceAttribution';
import { type OlderPage, ScrollBack, type ScrollBackState } from './scroll-back';
import type { Adjust } from './search';
import { attachSessionBreaks } from './sessions';
import { composeSnapshot, downloadPNG, legendLines, libraryNotice, snapshotName } from './snapshot';
import { barLength, type Staleness, staleAfter, staleLabels, staleness } from './staleness';

// One per layout and instrument, so drawings carry over a change of timeframe without a reload.
const drawingStores = new Map<string, DrawingStore>();
type ViewStep = 'left' | 'right' | 'page left' | 'page right' | 'in' | 'out' | 'reset';

const viewKeys: Record<string, ViewStep> = {
  ArrowLeft: 'left',
  ArrowRight: 'right',
  'Shift+ArrowLeft': 'page left',
  'Shift+ArrowRight': 'page right',
  '+': 'in',
  '=': 'in',
  '-': 'out',
  '0': 'reset',
};

const viewControls: [ViewStep, string, string][] = [
  ['left', 'Pan left', '‹'],
  ['right', 'Pan right', '›'],
  ['in', 'Zoom in', '+'],
  ['out', 'Zoom out', '−'],
  ['reset', 'Reset view', '⟲'],
];

const drawingStore = (layout: string, instrument: string) => {
  const key = `${layout} ${instrument}`;
  let store = drawingStores.get(key);
  if (!store) {
    store = new DrawingStore({
      list: async () => (await listDrawings({ layout, instrument })).items,
      batch: async (upserts, deletes) => {
        try {
          return (await batchUpdateDrawings({ layout, instrument, upserts, deletes })).items;
        } catch (err) {
          if (err instanceof ProblemError && err.problem.type === 'urn:wickframe:problem:conflict')
            throw new Conflict((err.problem as unknown as DrawingConflict).items);
          if (err instanceof ProblemError && err.problem.status === 403)
            throw new Invalid('access');
          if (err instanceof ProblemError && err.problem.status === 422) {
            const at = err.problem.errors?.[0]?.location ?? '';
            const m = /^body\.(upserts|deletes)\[(\d+)\]\.?(.*)$/.exec(at);
            if (!m) throw new Invalid(at || 'drawing');
            throw new Invalid(m[3] || 'drawing', {
              list: m[1] as 'upserts' | 'deletes',
              index: Number(m[2]),
            });
          }
          throw err;
        }
      },
    });
    drawingStores.set(key, store);
    syncTabs(store, key);
    if (typeof WebSocket === 'function') {
      const s = store;
      sharedConnection().follow({
        layout,
        onChange: (what, changed) => {
          if (what === 'drawings' && changed === instrument) void s.refresh().catch(() => {});
        },
      });
    }
  }
  return store;
};

/**
 * Shows drawing changes saved in another tab of the layout without a reload: each save is
 * announced on a BroadcastChannel and the other tabs read the drawings again. Without
 * BroadcastChannel a tab reads them again whenever it is shown.
 */
function syncTabs(store: DrawingStore, key: string) {
  const refresh = () => void store.refresh().catch(() => {});
  if (typeof BroadcastChannel !== 'function') {
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') refresh();
    });
    return;
  }
  const channel = new BroadcastChannel(`wickframe.drawings ${key}`);
  channel.onmessage = refresh;
  store.subscribe((_, state) => {
    if (state === 'saved') channel.postMessage(null);
  });
}

// The charts showing each store's drawings: more than one in a grid.
const sharing = new WeakMap<DrawingStore, Set<() => void>>();

/** Scales each pane as listed: the price pane's mode, then each indicator's by key. */
function applyScales(chart: CandleChart, listed: string) {
  const [price, byKey] = JSON.parse(listed) as [ScaleMode, [string, ScaleMode][]];
  chart.setScale(price);
  for (const [key, mode] of byKey) chart.setScale(mode, key);
}

/** Saves the drawings of a layout that are not saved yet. */
export async function flushDrawings(layout: string): Promise<void> {
  await Promise.all(
    [...drawingStores].filter(([k]) => k.startsWith(`${layout} `)).map(([, s]) => s.flush()),
  );
}

const saveLabels: Record<Exclude<SaveState, 'invalid'>, string | null> = {
  saved: null,
  conflict: 'A drawing was changed elsewhere; your edits were applied on top',
  failed: 'Drawings not saved yet; retrying',
};

const pageSize = 2000;
// Pan and zoom stay smooth up to this many bars (NFR-PERF-02).
const maxBars = 20_000;
// The view is reported once a pan or zoom settles.
const viewSettleMs = 2_000;

type TimeRange = { from: number; to: number };

type Page = OlderPage & {
  bars: Bar[];
  points: Record<string, IndicatorPoint[]>;
  gaps: Gap[] | undefined;
};

export function LiveChart({
  layout,
  instrument,
  tf,
  type = 'candles',
  volume = true,
  scale = 'linear',
  adjust = 'raw',
  indicators = [],
  range,
  onView,
  onLoaded,
  sync,
  height = 'h-[70vh]',
  tools = true,
  onAlert,
}: {
  layout: string;
  instrument: string;
  tf: GetCandlesTf;
  type?: ChartType;
  volume?: boolean;
  scale?: ScaleMode | undefined;
  /** How prices and indicators are adjusted for corporate actions. */
  adjust?: Adjust | 'raw' | undefined;
  indicators?: ChartIndicator[];
  /** The times to show once the bars load; the newest bars when absent. */
  range?: TimeRange | undefined;
  /** Called with the times shown once a pan or zoom settles, or undefined at the newest bar. */
  onView?: (range: TimeRange | undefined) => void;
  /** Called once the first bars are shown. */
  onLoaded?: () => void;
  /** The grid's sync, and this chart's pane in it. */
  sync?: { grid: GridSync; pane: number } | undefined;
  /** The chart's height, as a class. */
  height?: string;
  /** Whether the drawing tools and PNG export are shown. */
  tools?: boolean;
  /** Makes an alert on a drawing. */
  onAlert?: ((d: Drawing) => void) | undefined;
}) {
  const el = useRef<HTMLDivElement>(null);
  const readout = useRef<HTMLDivElement>(null);
  const queryClient = useQueryClient();
  const [notice, setNotice] = useState<Notice | null>(null);
  const [older, setOlder] = useState<ScrollBackState>('idle');
  // Bumped to load the chart anew when its bars would read adjusted for other actions.
  const [epoch, setEpoch] = useState(0);
  const catalogue = useListIndicators({ query: { enabled: indicators.length > 0 } }).data;
  const listing = useGetInstrument(instrument).data;
  const tickSize = listing?.tickSize;
  const sessionZone = listing && listing.session !== '24x7' ? listing.timezone : undefined;
  const [stale, setStale] = useState<{ why: Staleness; at: number } | null>(null);
  const [drawing, setDrawing] = useState<DrawingState>({
    placing: null,
    selected: undefined,
    hidden: 0,
  });
  const [saved, setSaved] = useState<string | null>(null);
  const described = useId();
  // The visible bars while the data table is shown, refreshed as the view settles.
  const [table, setTable] = useState<{
    bars: readonly Bar[];
    indicators: TableIndicator[];
  } | null>(null);
  const tableShown = useRef(false);
  const legend = useRef<ReadoutIndicator[]>([]);
  const visibleBars = () => {
    const c = shown.current.chart;
    const v = c?.view();
    const inView = (x: { t: number }) => !v || (x.t >= v.from && x.t <= v.to);
    setTable({
      bars: (c?.bars() ?? []).filter(inView),
      indicators: legend.current.map((ind) => ({
        ind,
        points: (c?.indicatorPoints(ind.key) ?? []).filter(inView),
      })),
    });
  };
  // Pans, zooms or resets the view, from the keyboard or the view buttons.
  const moveView = useRef((_: ViewStep) => {});
  const alerts = useListAlerts({ pageSize: 200 }).data?.items;
  const lines = useMemo(() => alertLines(alerts, instrument, tf), [alerts, instrument, tf]);
  // Read by the chart, which reloads its drawings when they change.
  const shownAlerts = useRef({
    lines,
    reload: () => {},
    move: (_id: string, _side: 'b' | 'upper', _price: number) => {},
  });
  shownAlerts.current.lines = lines;
  useEffect(() => {
    if (lines) shownAlerts.current.reload();
  }, [lines]);
  const layer = useRef<DrawingLayer>(undefined);
  const source = useListSources().data?.items.find(
    (s) => s.slug === instrument.slice(0, instrument.indexOf(':')),
  );
  const freshness = freshnessOf(instrument, source);
  // The chart and how it is drawn, for the effects that change it without rebuilding it.
  const shown = useRef<{
    chart?: CandleChart;
    tickSize?: number | undefined;
    sessionZone?: string | undefined;
    type: ChartType;
    volume: boolean;
    scales: string;
    staleAfter: number;
    source?: string | undefined;
  }>({ type, volume, scales: '', staleAfter: staleAfter(tf, freshness) });
  const view = useRef({ range, onView, onLoaded, sync });
  view.current = { range, onView, onLoaded, sync };
  Object.assign(shown.current, {
    tickSize,
    sessionZone,
    type,
    volume,
    staleAfter: staleAfter(tf, freshness),
    source: source?.name,
  });
  // A new list is an equal one after every render, so the chart is rebuilt
  // only when this changes; a change of scale is applied to it instead.
  const listed = JSON.stringify(indicators.map(({ scale: _, ...ind }) => ind));
  // Each pane's scale: the price pane's, then each indicator's by key.
  const scales = JSON.stringify([
    scale,
    indicators.map((ind) => [indicatorKey(ind), ind.scale ?? 'linear']),
  ]);
  shown.current.scales = scales;
  // biome-ignore lint/correctness/useExhaustiveDependencies: epoch only loads the chart anew
  useEffect(() => {
    if (!el.current || !readout.current) return;
    const specs: IndicatorSpec[] = (JSON.parse(listed) as ChartIndicator[]).map((ind) => ({
      key: indicatorKey(ind),
      ...ind,
    }));
    // The chart waits for the catalogue, and draws no unknown indicator.
    if (specs.length > 0 && !catalogue) return;
    const lines: IndicatorLines[] = [];
    const named: ReadoutIndicator[] = [];
    legend.current = named;
    for (const spec of specs) {
      const d = catalogue?.indicators.find((d) => d.id === spec.id);
      if (!d) continue;
      named.push({
        key: spec.key,
        label: indicatorLabel(d, spec),
        outputs: d.outputs.map((o) => o.id),
        volumes: d.outputs.filter((o) => o.kind === 'volume').map((o) => o.id),
        range: d.range !== undefined,
      });
      const param = (id: string) =>
        Number(spec.params[id] ?? d.params.find((p) => p.id === id)?.schema.default);
      lines.push({
        key: spec.key,
        outputs: d.outputs.map((o) => o.id),
        kinds: Object.fromEntries(d.outputs.map((o) => [o.id, o.kind])),
        shifts: Object.fromEntries(
          d.outputs.flatMap((o) =>
            o.shift ? [[o.id, o.shift.sign * (param(o.shift.param) - 1)]] : [],
          ),
        ),
        pane: d.pane,
        levels: d.levels,
        ...(d.range && { range: d.range as [number, number] }),
      });
    }
    const drawn = specs.filter((s) => lines.some((l) => l.key === s.key));
    setNotice(null);
    const chart = createCandleChart(el.current, lines, shown.current, barLength(tf));
    shown.current.chart = chart;
    applyScales(chart, shown.current.scales);
    const store = drawingStore(layout, instrument);
    const peers = sharing.get(store) ?? new Set<() => void>();
    sharing.set(store, peers);
    const reload = () => drawings.layer.load([...store.drawings, ...shownAlerts.current.lines]);
    const drawings = attachDrawings(el.current, chart, {
      onChange: (c) => {
        if (c.kind === 'put' && c.drawing.alert) {
          const { id, side } = c.drawing.alert;
          const p = c.drawing.anchors[0]?.p;
          if (p !== undefined) shownAlerts.current.move(id, side, p);
          return;
        }
        store.apply(c);
        // Another chart of the grid may show the same drawings.
        for (const p of peers) if (p !== reload) p();
      },
      onState: setDrawing,
      steps: () => ({ barMs: barLength(tf), tick: shown.current.tickSize ?? 0.01 }),
      formatPrice: (p) =>
        formatPrice(p, shown.current.tickSize ? decimalsFromTick(shown.current.tickSize) : 2),
    });
    layer.current = drawings.layer;
    moveView.current = (step) => {
      const v = chart.view();
      if (step === 'reset' || !v) return chart.resetView();
      const span = v.to - v.from;
      const pan = step === 'page left' || step === 'page right' ? span : span / 10;
      chart.setView(
        step === 'in'
          ? { from: v.to - span / 1.25, to: v.to }
          : step === 'out'
            ? { from: v.to - span * 1.25, to: v.to }
            : step === 'left' || step === 'page left'
              ? { from: v.from - pan, to: v.to - pan }
              : { from: v.from + pan, to: v.to + pan },
      );
    };
    // The keyboard pans and zooms the focused chart, when the selected drawing doesn't take the key.
    const container = el.current;
    const navigate = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
      const step = viewKeys[`${e.shiftKey ? 'Shift+' : ''}${e.key}`] ?? viewKeys[e.key];
      if (!step) return;
      e.preventDefault();
      moveView.current(step);
    };
    container.addEventListener('keydown', navigate);
    peers.add(reload);
    shownAlerts.current.reload = reload;
    reload();
    const joined = view.current.sync;
    const leave = joined?.grid.join(joined.pane, chart);
    chart.onCrosshair((t) => joined?.grid.crosshairAt(joined.pane, t));
    if (barLength(tf) < barLength('1D'))
      attachSessionBreaks(chart, () => shown.current.sessionZone);
    const unsubscribe = store.subscribe((_, state, field) => {
      drawings.layer.unsaved = new Set(store.refused.keys());
      // Only a conflict or a load changes what is shown, and a save may land mid-drag.
      if (state === undefined || state === 'conflict') reload();
      else chart.redraw();
      if (state === 'invalid' && field === 'access')
        setSaved('Drawings are not saved: this layout is shared with you read only');
      else if (state === 'invalid')
        setSaved(`A drawing was not saved: its ${field} was refused. Edit or delete it`);
      else if (state) setSaved(saveLabels[state]);
    });
    store.load().catch(() => setSaved(saveLabels.failed));
    const show = readoutView(readout.current, named);
    chart.onReadout((r) => {
      const { tickSize, source } = shown.current;
      show(r, tickSize ? decimalsFromTick(tickSize) : 2, source);
    });
    if (shown.current.tickSize) chart.setTickSize(shown.current.tickSize);
    const candles = (params: { to: number; limit: number }, signal: AbortSignal) =>
      queryClient.fetchQuery(
        getGetCandlesQueryOptions({ instrument, tf, adjust, ...params }, { request: { signal } }),
      );
    const series = (
      s: IndicatorSpec,
      params: { from?: number; to: number; limit: number },
      signal: AbortSignal,
    ) =>
      queryClient.fetchQuery(
        getGetIndicatorSeriesQueryOptions(
          s.id,
          { instrument, tf, adjust, ...params, params: JSON.stringify(s.params) },
          { request: { signal } },
        ),
      );
    // The corporate actions the bars shown are adjusted for, and the next ex-date, from
    // which they would read adjusted differently (04-market-data §9).
    let adjusted: string | undefined;
    let until = Number.POSITIVE_INFINITY;
    const again = () => setEpoch((e) => e + 1);
    const scroll = new ScrollBack<Page>({
      load: async (to, limit, signal) => {
        const [page, ...pages] = await Promise.all([
          candles({ to, limit }, signal),
          ...drawn.map((s) => series(s, { to, limit }, signal)),
        ]);
        if (page.adjusted !== adjusted || pages.some((p) => p.adjusted !== adjusted)) {
          again();
          throw new Error('the corporate actions changed');
        }
        const first = page.bars[0]?.t;
        const points: Record<string, IndicatorPoint[]> = {};
        for (const [i, s] of drawn.entries()) {
          let p = pages[i];
          let got = p?.points ?? [];
          // An indicator's page can end short of the candles'; its own nextTo goes on.
          while (first !== undefined && p?.nextTo !== undefined && (got[0]?.t ?? to + 1) > first) {
            p = await series(s, { from: first, to: p.nextTo, limit }, signal);
            got = [...p.points, ...got];
          }
          points[s.key] = got.filter((v) => first !== undefined && v.t >= first);
        }
        return {
          bars: page.bars,
          points,
          gaps: page.gaps,
          nextTo: page.nextTo,
          complete: page.historyComplete,
        };
      },
      prepend: ({ bars, points, gaps }) => {
        chart.prepend(bars, points, gaps);
        stop.shown(bars.map((b) => ({ t: b.t, rev: b.rev ?? 0 })));
      },
      nearStart: () => chart.nearStart(),
      count: () => chart.bars().length,
      onState: setOlder,
      maxBars,
      pageSize,
    });
    // Unset until the bars load and the range is restored, so that is not reported.
    let reported: string | undefined;
    let settle: ReturnType<typeof setTimeout> | undefined;
    let tableSettle: ReturnType<typeof setTimeout> | undefined;
    chart.onViewChange(() => {
      scroll.check();
      if (tableShown.current) {
        clearTimeout(tableSettle);
        tableSettle = setTimeout(visibleBars, 200);
      }
      if (joined) joined.grid.viewed(joined.pane);
      if (reported === undefined) return;
      clearTimeout(settle);
      settle = setTimeout(() => {
        const v = chart.view();
        const last = chart.bars().at(-1)?.t;
        const at = v && last !== undefined && v.to < last ? v : undefined;
        if (JSON.stringify(at ?? null) === reported) return;
        reported = JSON.stringify(at ?? null);
        view.current.onView?.(at);
      }, viewSettleMs);
    });
    let socket: 'connected' | 'reconnecting' = 'connected';
    let source: SourceState = 'connected';
    let updatedAt = Date.now();
    let why: Staleness | null = null;
    const check = () => {
      const now = staleness(
        socket,
        source,
        chart.bars().at(-1)?.t,
        shown.current.staleAfter,
        Date.now(),
      );
      if (now === why) return;
      why = now;
      chart.setStale(why !== null);
      setStale(why === null ? null : { why, at: updatedAt });
    };
    // A bar grows old with no message to say so.
    const ageing = setInterval(check, 1_000);
    const stop = sharedConnection().subscribe({
      instrument,
      tf,
      indicators: drawn,
      adjust,
      loadHistory: async (to, signal) => {
        // One load at a time: this one replaces the newest bars.
        scroll.pause();
        const [page, ...pages] = await Promise.all([
          candles({ to, limit: pageSize }, signal),
          ...drawn.map((s) => series(s, { to, limit: pageSize }, signal)),
        ]).catch((err: unknown) => {
          // The retry of a failed load can be refused, so the bars shown can be paged
          // back meanwhile. An aborted load has a newer load or a teardown behind it.
          if (!signal.aborted) scroll.resume();
          throw err;
        });
        if (
          pages.some((p) => p.adjusted !== page.adjusted) ||
          (adjusted !== undefined && page.adjusted !== adjusted)
        ) {
          again();
          return [];
        }
        adjusted = page.adjusted;
        until = page.adjustedUntil ?? Number.POSITIVE_INFINITY;
        const first = page.bars[0]?.t;
        // After an outage longer than a page, the page starts after the newest bar shown,
        // and keeping the older bars would join them with the bars between cut out. An
        // empty page has no newer bars to cut the shown ones off from, so they stay.
        if (first !== undefined && first > (chart.bars().at(-1)?.t ?? first)) chart.clear();
        // Older bars still shown are kept, and so is where the next older page ends.
        const oldest = chart.bars()[0]?.t;
        const kept = oldest !== undefined && oldest < (first ?? Number.POSITIVE_INFINITY);
        chart.setData(page.bars, page.gaps);
        for (const [i, s] of drawn.entries()) chart.setIndicator(s.key, pages[i]?.points ?? []);
        scroll.resume(kept ? undefined : { nextTo: page.nextTo, complete: page.historyComplete });
        if (reported === undefined) {
          const { range, onLoaded } = view.current;
          if (range) chart.setView(range);
          reported = JSON.stringify(range ?? null);
          onLoaded?.();
        }
        return chart.bars().map((b) => ({ t: b.t, rev: b.rev ?? 0 }));
      },
      onCandle: (c, historical) => {
        if (c.t >= until) {
          again();
          return;
        }
        updatedAt = Date.now();
        chart.update(c, historical);
      },
      onIndicator: (v, historical) => chart.updateIndicator(v.key, v, historical),
      onError: (_, message) => setNotice({ kind: 'error', message }),
      onSource: (state) => {
        source = state;
        check();
      },
      onStatus: (status) => {
        setNotice(status === 'unreachable' ? { kind: 'unreachable' } : null);
        socket = status === 'connected' ? 'connected' : 'reconnecting';
        // The server sends the source's state again if it is not connected.
        if (status === 'connected') source = 'connected';
        check();
        // The sources may have failed to load while the server was away.
        if (status === 'connected')
          void queryClient.invalidateQueries({ queryKey: getListSourcesQueryKey() });
      },
    });
    return () => {
      container.removeEventListener('keydown', navigate);
      leave?.();
      peers.delete(reload);
      shownAlerts.current.reload = () => {};
      unsubscribe();
      clearTimeout(settle);
      void store.flush();
      drawings.destroy();
      layer.current = undefined;
      clearInterval(ageing);
      setStale(null);
      scroll.pause();
      setOlder('idle');
      stop();
      chart.destroy();
    };
  }, [layout, instrument, tf, adjust, listed, catalogue, queryClient, epoch]);
  useEffect(() => {
    if (tickSize) shown.current.chart?.setTickSize(tickSize);
  }, [tickSize]);
  useEffect(() => {
    if (sessionZone) shown.current.chart?.redraw();
  }, [sessionZone]);
  useEffect(() => shown.current.chart?.setType(type), [type]);
  useEffect(() => shown.current.chart?.setVolume(volume), [volume]);
  useEffect(() => {
    if (shown.current.chart) applyScales(shown.current.chart, scales);
  }, [scales]);
  // A dragged alert line, or one put back by undo, moves the alert's threshold.
  const moves = useRef(Promise.resolve());
  const moveAlert = async (id: string, side: 'b' | 'upper', price: number) => {
    // As cached now, after the moves before it, so it is sent at the version they stored.
    const a = queryClient
      .getQueriesData<AlertPage>({ queryKey: getListAlertsQueryKey() })
      .flatMap(([, page]) => page?.items ?? [])
      .find((x) => x.id === id);
    if (!a) return;
    const p = tickSize ? Number(price.toFixed(decimalsFromTick(tickSize))) : price;
    try {
      const moved = await updateAlert(a.id, movedAlert(a, side, p), {
        headers: { 'If-Match': `"${a.version}"` },
      });
      queryClient.setQueriesData<AlertPage>({ queryKey: getListAlertsQueryKey() }, (page) =>
        page ? { ...page, items: page.items.map((x) => (x.id === a.id ? moved : x)) } : page,
      );
      setSaved(null);
    } catch (err) {
      setSaved(`The alert “${a.name}” was not moved: ${problemText(err)}`);
      await queryClient.invalidateQueries({ queryKey: getListAlertsQueryKey() });
    }
  };
  shownAlerts.current.move = (id, side, price) => {
    moves.current = moves.current.then(() => moveAlert(id, side, price));
  };
  // The chart as shown, with its legend, instrument and attribution, as a PNG (FR-CHART-12).
  const exportPNG = async () => {
    const chart = shown.current.chart;
    if (!chart || !el.current || !readout.current) return;
    const shot = chart.screenshot();
    const palette = chart.palette();
    const muted = getComputedStyle(document.documentElement).getPropertyValue('--chart-text');
    const now = Date.now();
    const at = `${new Date(now).toISOString().slice(0, 16).replace('T', ' ')} UTC`;
    const canvas = composeSnapshot(
      shot,
      {
        header: [`${instrument} · ${tf} · ${at}`, ...legendLines(readout.current)],
        footer: [...(source ? [attributionText(source)] : []), libraryNotice],
      },
      {
        background: palette.background,
        ink: palette.ink,
        muted: muted.trim() || palette.ink,
        font: palette.font,
      },
      shot.width / Math.max(1, el.current.clientWidth),
    );
    await downloadPNG(canvas, snapshotName(instrument, tf, now));
  };
  // Stored bars as the Wickframe CSV, which imports back as it is, or Parquet (FR-DATA-15).
  const exportBars = (format: 'csv' | 'parquet', visible: boolean) => {
    const chart = shown.current.chart;
    const v = chart?.view() ?? undefined;
    const bars = chart?.bars() ?? [];
    const a = document.createElement('a');
    a.href = getExportCandlesUrl({
      instrument,
      tf,
      format,
      ...(visible && { from: v?.from ?? bars[0]?.t ?? 0, to: v?.to ?? bars.at(-1)?.t ?? 0 }),
    });
    a.download = '';
    a.click();
  };
  const viewButtons = (
    <fieldset className="flex gap-1">
      <legend className="sr-only">View</legend>
      {viewControls.map(([step, label, mark]) => (
        <button
          key={step}
          type="button"
          aria-label={label}
          title={label}
          onClick={() => moveView.current(step)}
          className="min-h-6 min-w-6 rounded-md border border-border px-1.5 text-xs focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2"
        >
          <span aria-hidden="true">{mark}</span>
        </button>
      ))}
    </fieldset>
  );
  return (
    <div className="flex flex-col gap-2">
      {tools && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <DrawingToolbar layer={layer.current} state={drawing} onAlert={onAlert} />
          <details className="relative ml-auto text-xs">
            <summary className="cursor-pointer list-none rounded-md border border-border px-2 py-1 focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2">
              Export data
            </summary>
            <div className="absolute right-0 z-20 mt-1 flex w-48 flex-col rounded-md border border-border bg-surface p-1 shadow">
              {([true, false] as const).flatMap((visible) =>
                (['csv', 'parquet'] as const).map((format) => (
                  <button
                    key={`${visible}-${format}`}
                    type="button"
                    onClick={() => exportBars(format, visible)}
                    className="rounded px-2 py-1 text-left hover:bg-accent hover:text-accent-foreground"
                  >
                    {visible ? 'Visible bars' : 'All stored bars'} ·{' '}
                    {format === 'csv' ? 'CSV' : 'Parquet'}
                  </button>
                )),
              )}
            </div>
          </details>
          {viewButtons}
          <button
            type="button"
            aria-pressed={table !== null}
            onClick={() => {
              tableShown.current = table === null;
              if (tableShown.current) visibleBars();
              else setTable(null);
            }}
            className="rounded-md border border-border px-2 py-1 text-xs focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2 aria-pressed:bg-accent aria-pressed:text-accent-foreground"
          >
            Data table
          </button>
          <button
            type="button"
            onClick={() => exportPNG().catch(() => setSaved('The PNG could not be made'))}
            className="rounded-md border border-border px-2 py-1 text-xs focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2"
          >
            Export PNG
          </button>
        </div>
      )}
      <p id={described} className="sr-only">
        The arrow keys pan, with Shift a screen at a time, plus and minus zoom, and 0 resets the
        view.
        {tools && ' The data table lists the values of the bars in view.'}
      </p>
      <div
        className={`relative w-full ${height}`}
        onPointerEnter={() => sync?.grid.lead(sync.pane)}
      >
        <div
          ref={el}
          // Takes focus on a click or Tab, so the keys reach the drawings and the view; an
          // application, so a screen reader passes them on.
          // biome-ignore lint/a11y/noNoninteractiveTabindex: the canvas is operated by keyboard.
          tabIndex={0}
          role="application"
          aria-roledescription="chart"
          aria-label={`${instrument} ${tf}`}
          aria-describedby={described}
          className="h-full w-full focus-visible:outline-2 focus-visible:outline-accent"
        />
        <div className="pointer-events-none absolute top-2 left-2 z-10 flex flex-col items-start gap-1 text-sm">
          <div ref={readout} className="num flex flex-col gap-0.5 rounded-sm bg-surface/80 px-1" />
          {older === 'start' ? (
            <div
              role="status"
              className="pointer-events-auto rounded-md border border-border bg-surface px-2 py-1 text-muted-foreground text-xs"
            >
              No more history from this source ·{' '}
              <Link to="/settings/import" search={{ instrument }} className="underline">
                import a file for older bars
              </Link>
            </div>
          ) : (
            older !== 'idle' && (
              <div
                role="status"
                className="rounded-md border border-border bg-surface px-2 py-1 text-muted-foreground text-xs"
              >
                {older === 'loading' ? 'Loading older bars…' : 'Showing the newest 20,000 bars'}
              </div>
            )
          )}
          {saved && (
            <div
              role="status"
              className="rounded-md border border-border bg-surface px-2 py-1 text-warning text-xs"
            >
              {saved}
            </div>
          )}
          {stale && (
            <div
              role="status"
              className="flex items-center gap-1 rounded-md border border-border bg-surface px-2 py-1 text-warning text-xs"
            >
              <svg
                aria-hidden="true"
                viewBox="0 0 16 16"
                className="size-3.5"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.5"
              >
                <path d="M8 1.5 15 14H1Z" strokeLinejoin="round" />
                <path d="M8 6v4M8 12v.5" strokeLinecap="round" />
              </svg>
              {staleLabels[stale.why]} · last update{' '}
              {new Date(stale.at).toISOString().slice(11, 19)} UTC
            </div>
          )}
        </div>
        {notice && <ChartNotice notice={notice} onRetry={() => sharedConnection().retry()} />}
      </div>
      {!tools && viewButtons}
      {table && (
        <BarTable
          caption={`${instrument} ${tf}, the bars in view`}
          bars={table.bars}
          indicators={table.indicators}
          decimals={tickSize ? decimalsFromTick(tickSize) : 2}
        />
      )}
    </div>
  );
}
