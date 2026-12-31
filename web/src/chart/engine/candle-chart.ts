// SPDX-License-Identifier: AGPL-3.0-only

import {
  AreaSeries,
  BarSeries,
  CandlestickSeries,
  ColorType,
  createChart,
  HistogramSeries,
  type IChartApi,
  type IPriceLine,
  type IPrimitivePaneRenderer,
  type IPrimitivePaneView,
  type ISeriesPrimitive,
  LineSeries,
  type Logical,
  type PriceFormat,
  PriceScaleMode,
  type PrimitiveHoveredItem,
  type SeriesAttachedParameter,
  type SeriesDataItemTypeMap,
  type SeriesDefinition,
  type SeriesPartialOptionsMap,
  type SeriesType,
  type Time,
  type UTCTimestamp,
} from 'lightweight-charts';
import { decimalsFromTick, formatPrice } from '../../lib/format';
import {
  indexAtOrBefore,
  indexOfTime,
  logicalToTime,
  prependOlder,
  replaceFrom,
  timeToLogical,
  upsert,
} from '../model/bars';

export interface Bar {
  t: number; // open time, Unix ms UTC
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  rev?: number;
}

/** A stretch, [from, to) in Unix ms UTC, whose bars the source cannot provide. */
export interface Gap {
  from: number;
  to: number;
}

/** How the price is drawn; line and area draw the close. */
export type ChartType = 'candles' | 'bars' | 'line' | 'area';

/** How a pane's prices are scaled: as they are, logarithmically, or as a change from the first shown. */
export type ScaleMode = 'linear' | 'log' | 'percent';

const scaleModes: Record<ScaleMode, PriceScaleMode> = {
  linear: PriceScaleMode.Normal,
  log: PriceScaleMode.Logarithmic,
  percent: PriceScaleMode.Percentage,
};

/**
 * How an output is drawn: a line, a dot per bar, a column from zero in the colour of its
 * sign, or a column in the colour of its bar's direction.
 */
const outputKinds = ['line', 'dots', 'histogram', 'volume'] as const;
export type OutputKind = (typeof outputKinds)[number];

/** An indicator drawn as one series per output, a line unless kinds says otherwise. */
export interface IndicatorLines {
  key: string;
  outputs: string[];
  kinds?: Record<string, OutputKind>;
  /** Bars an output is drawn from the bar it belongs to: later if positive, earlier if negative. */
  shifts?: Record<string, number>;
  /** Over the candles, or in a pane of its own below them. */
  pane: 'overlay' | 'separate';
  levels: number[];
  range?: [number, number];
}

/** An indicator's outputs for one bar, null where there is no value. */
export interface IndicatorPoint {
  t: number;
  values: Record<string, number | null>;
}

/** What the crosshair points at, or the newest bar when it is off the chart. */
export interface Readout {
  /** None on a gap's band. */
  bar?: Bar | undefined;
  /** The gap the crosshair is on, or next to. */
  gap?: Gap | undefined;
  /** The close of the bar before, if it is shown. */
  previousClose?: number | undefined;
  /**
   * Each indicator's values for the bar, with its line colour, and for one in a pane of its
   * own, that pane's top in CSS pixels from the chart's top.
   */
  indicators: {
    key: string;
    color: string;
    values: Record<string, number | null>;
    top?: number | undefined;
  }[];
}

export interface CandleChart {
  /**
   * Replaces the bars from the first one given on, keeping older ones. Where one of the gaps
   * starts between two bars, lines are not drawn across it and a band marks it.
   */
  setData(bars: Bar[], gaps?: Gap[]): void;
  /** Updates the last bar or appends a newer one; historical updates an older bar. */
  update(bar: Bar, historical?: boolean): void;
  /** Replaces an indicator's values from the first one given on, keeping older ones. */
  setIndicator(key: string, points: IndicatorPoint[]): void;
  /** Updates an indicator's last value or appends a newer one; historical updates an older one. */
  updateIndicator(key: string, point: IndicatorPoint, historical?: boolean): void;
  /**
   * Adds the bars, and each indicator's values, that are older than those shown, keeping
   * in view what the user is looking at.
   */
  prepend(bars: Bar[], points: Record<string, IndicatorPoint[]>, gaps?: Gap[]): void;
  /** Forgets the bars, indicator values and gaps shown, so the next setData and setIndicator replace them all. */
  clear(): void;
  /**
   * Shows prices with the tick size's decimals and steps, on the price axis and line and
   * for indicators in price units: those without a fixed range.
   */
  setTickSize(tick: number): void;
  /** Draws the price another way, keeping the bars and the view. */
  setType(type: ChartType): void;
  /** Shows or hides the volume at the bottom of the price pane. */
  setVolume(shown: boolean): void;
  /** Scales the price pane, or the pane of the indicator with key; its overlays follow it. */
  setScale(mode: ScaleMode, key?: string): void;
  /** Dims the price line while the bars may not be the market as it is now. */
  setStale(stale: boolean): void;
  /**
   * The x of a time in CSS pixels of the price pane, between bars, before the first and
   * after the last too; null without bars.
   */
  timeToX(t: number): number | null;
  /** The time at an x; the inverse of timeToX. */
  xToTime(x: number): number | null;
  priceToY(p: number): number | null;
  yToPrice(y: number): number | null;
  /** The chart, its panes and axes and what overlays draw, as an image at the device's pixel ratio. */
  screenshot(): HTMLCanvasElement;
  /** The price pane's size in CSS pixels. */
  paneSize(): { width: number; height: number };
  /** Draws over the price pane on every repaint; returns a function that removes it. */
  addOverlay(overlay: Overlay): () => void;
  /** Repaints the overlays. */
  redraw(): void;
  /** Off while a drawing has the pointer, so a drag does not also pan or zoom the chart. */
  setPanZoom(enabled: boolean): void;
  /** The colours and font for overlays, which are repainted when the theme changes. */
  palette(): {
    ink: string;
    series: readonly string[];
    warning: string;
    background: string;
    font: string;
    up: string;
    down: string;
  };
  /** The bars shown, oldest first. */
  bars(): readonly Bar[];
  /** Whether the view reaches within a few bars of the oldest, or there are none. */
  nearStart(): boolean;
  /** Calls f whenever the user pans or zooms, and when the bars change. */
  onViewChange(f: () => void): void;
  /** The times at the left and right edges of the view; null without bars. */
  view(): { from: number; to: number } | null;
  /** Shows the times from from to to, before the first bar and after the last too. */
  setView(range: { from: number; to: number }): void;
  /** Shows the newest bars at the default spacing, as the chart opens. */
  resetView(): void;
  /** An indicator's values shown, oldest first. */
  indicatorPoints(key: string): readonly IndicatorPoint[];
  /**
   * Calls f with the readout whenever the crosshair moves, the bars or values change, or
   * how they are shown does.
   */
  onReadout(f: (readout: Readout | undefined) => void): void;
  /** Calls f with the open time under the crosshair as the user moves it, undefined off the chart. */
  onCrosshair(f: (t: number | undefined) => void): void;
  /** Puts the crosshair on the close of the bar open at t, or takes it off with undefined. */
  setCrosshair(t: number | undefined): void;
  destroy(): void;
}

/** Something drawn over the price pane, in CSS pixels. */
export interface Overlay {
  draw(ctx: CanvasRenderingContext2D): void;
  /** The cursor for the pointer at (x, y), or null to keep the chart's. */
  cursorAt?(x: number, y: number): string | null;
}

// The library sets the cursor on its own canvases, so it comes from a primitive's hit test.
class OverlayPrimitive implements ISeriesPrimitive<Time> {
  request: (() => void) | undefined;
  private readonly views: readonly IPrimitivePaneView[];

  constructor(private readonly overlay: Overlay) {
    const renderer: IPrimitivePaneRenderer = {
      draw: (target) => target.useMediaCoordinateSpace(({ context }) => overlay.draw(context)),
    };
    this.views = [{ zOrder: () => 'normal', renderer: () => renderer }];
  }

  attached({ requestUpdate }: SeriesAttachedParameter<Time>): void {
    this.request = requestUpdate;
  }

  detached(): void {
    this.request = undefined;
  }

  paneViews(): readonly IPrimitivePaneView[] {
    return this.views;
  }

  hitTest(x: number, y: number): PrimitiveHoveredItem | null {
    const cursorStyle = this.overlay.cursorAt?.(x, y);
    return cursorStyle ? { externalId: 'overlay', zOrder: 'top', cursorStyle } : null;
  }
}

// How close to the oldest bar the view must come for older bars to be wanted.
const nearStartBars = 50;

// The light tokens, for environments without styles.
const seriesFallback = ['#6e37c3', '#5a5005', '#0f7d87', '#a01996', '#dc0aaa', '#552369'];

/**
 * The chart's colours, read from the design tokens (src/ui/tokens.css) so the chart always
 * matches the UI theme. The fallbacks are the light tokens, for environments without styles.
 */
export function chartTheme() {
  const css = getComputedStyle(document.documentElement);
  const token = (name: string, fallback: string) => css.getPropertyValue(name).trim() || fallback;
  const up = token('--chart-up', '#12945c');
  const down = token('--chart-down', '#d64541');
  const grid = token('--chart-grid', '#efefec');
  const text = token('--chart-text', '#585f67');
  const border = token('--border', '#dedfdb');
  return {
    chart: {
      layout: {
        background: { type: ColorType.Solid, color: token('--chart-background', '#ffffff') },
        textColor: text,
        fontFamily: token('--font-ui', 'system-ui, sans-serif'),
      },
      grid: { vertLines: { color: grid }, horzLines: { color: grid } },
      rightPriceScale: { borderColor: border },
      timeScale: { borderColor: border },
    },
    candles: {
      upColor: up,
      downColor: down,
      borderUpColor: up,
      borderDownColor: down,
      wickUpColor: up,
      wickDownColor: down,
    },
    level: text,
    line: token('--chart-line', '#16181b'),
    area: token('--chart-area', 'rgb(22 24 27 / 0.12)'),
    gap: token('--chart-gap', '#8c9198'),
    warning: token('--warning', '#8a6000'),
    volume: {
      up: token('--chart-up-muted', 'rgb(18 148 92 / 0.35)'),
      down: token('--chart-down-muted', 'rgb(214 69 65 / 0.35)'),
    },
    series: seriesFallback.map((c, i) => token(`--chart-series-${i + 1}`, c)),
  };
}

/** Calls onChange whenever the theme or up/down palette changes; returns a stop function. */
function watchTheme(onChange: () => void): () => void {
  const observer = new MutationObserver(onChange);
  observer.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['data-theme', 'data-palette'],
  });
  const dark = window.matchMedia?.('(prefers-color-scheme: dark)');
  dark?.addEventListener('change', onChange);
  return () => {
    observer.disconnect();
    dark?.removeEventListener('change', onChange);
  };
}

const time = (t: number) => (t / 1000) as UTCTimestamp;

const ohlc = (b: Bar) => ({ time: time(b.t), open: b.o, high: b.h, low: b.l, close: b.c });
const close = (b: Bar) => ({ time: time(b.t), value: b.c });

// A null value is a whitespace point, so there is no point rather than a fall to 0.
const toLine = (p: IndicatorPoint, output: string) => {
  const value = p.values[output];
  return value == null ? { time: time(p.t) } : { time: time(p.t), value };
};

/**
 * Marks the frame that draws the first bars and, replacing the last, the one
 * that draws the latest live update, which the end-to-end and performance
 * tests wait on (docs/perf.md).
 */
export const firstPaintMark = 'wickframe:first-paint';
export const liveMark = 'wickframe:live';

// The library draws in an animation frame it requests when data changes, so a
// frame requested after it runs once the bars are drawn.
const markFrame = (name: string) => requestAnimationFrame(() => performance.mark(name));

type Split = ReturnType<typeof addSplit>;

// Bars the newest series holds before the rest takes them over.
const newestMax = 100;

/**
 * Adds a series drawn as two: its newest points, up to newestMax, in a series of
 * their own, and the rest. Lightweight Charts rebuilds every point of a series on
 * each update, 20,000 at the bar cap, so live updates stay cheap and the rest
 * changes once every newestMax bars. A joined series, a line, starts its newest
 * points at the last of the rest, to draw the segment between them. A whole series
 * keeps every point in one: the library takes a percentage from each series' own first
 * point shown, so two would draw on two bases.
 */
function addSplit<T extends SeriesType>(
  chart: IChartApi,
  def: SeriesDefinition<T>,
  options: SeriesPartialOptionsMap[T],
  pane = 0,
  joined = false,
) {
  type Point = SeriesDataItemTypeMap[T];
  // Added first, as the library stacks a price scale's labels around its first series'
  // label, and drawn last, over the rest, as its price line is.
  const newest = chart.addSeries(def, options, pane);
  const rest = chart.addSeries(
    def,
    { ...options, lastValueVisible: false, priceLineVisible: false },
    pane,
  );
  rest.setSeriesOrder(newest.seriesOrder());
  // Every point; rest draws those before split, newest those from start().
  let all: Point[] = [];
  let split = 0;
  let whole = false;
  const start = () => Math.max(0, split - (joined ? 1 : 0));
  const draw = () => {
    split = whole ? 0 : Math.max(0, all.length - 1);
    rest.setData(all.slice(0, split));
    newest.setData(all.slice(start()));
  };
  return {
    setData: (data: readonly Point[]) => {
      all = [...data];
      draw();
    },
    update: (point: Point, historical?: boolean) => {
      const last = all.at(-1);
      if (last === undefined || point.time > last.time) {
        all.push(point);
        if (!whole && all.length - split > newestMax) draw();
        else newest.update(point);
        return;
      }
      const i = all.findLastIndex((p) => p.time === point.time);
      // The library refuses a time it does not have, as it did before the split.
      if (i < 0) return rest.update(point, historical);
      all[i] = point;
      if (i < split) rest.update(point, historical);
      if (i >= start()) newest.update(point, historical);
    },
    applyOptions: (o: SeriesPartialOptionsMap[T]) => {
      rest.applyOptions(o);
      newest.applyOptions(o);
    },
    options: () => newest.options(),
    setWhole: (next: boolean) => {
      whole = next;
      draw();
    },
    setSeriesOrder: (order: number) => {
      rest.setSeriesOrder(order);
      newest.setSeriesOrder(order + 1);
    },
    remove: () => {
      chart.removeSeries(rest);
      chart.removeSeries(newest);
    },
    // On newest, which has data whenever the series does: the library maps prices and
    // draws price lines only on a series with data.
    priceScale: () => newest.priceScale(),
    createPriceLine: newest.createPriceLine.bind(newest),
    priceToCoordinate: (p: number) => newest.priceToCoordinate(p),
    coordinateToPrice: (y: number) => newest.coordinateToPrice(y),
    setCrosshair: (p: number, t: Time) => chart.setCrosshairPosition(p, t, newest),
  };
}

export function createCandleChart(
  el: HTMLElement,
  indicators: IndicatorLines[] = [],
  view: { type: ChartType; volume: boolean } = { type: 'candles', volume: true },
  barMs = 60_000,
): CandleChart {
  let colours = chartTheme();
  const chart = createChart(el, {
    ...colours.chart,
    autoSize: true,
    timeScale: { ...colours.chart.timeScale, timeVisible: true },
    // A hovered series would otherwise be drawn last, over the drawings.
    hoveredSeriesOnTop: false,
  });
  // Under the price, on a scale of its own in the bottom fifth of the pane.
  const volume = addSplit(chart, HistogramSeries, {
    priceScaleId: 'volume',
    priceFormat: { type: 'volume' },
    lastValueVisible: false,
    priceLineVisible: false,
    visible: view.volume,
  });
  volume.priceScale().applyOptions({ scaleMargins: { top: 0.8, bottom: 0 } });
  const toVolume = (b: Bar) => ({
    time: time(b.t),
    value: b.v,
    color: b.c >= b.o ? colours.volume.up : colours.volume.down,
  });
  let type = view.type;
  let priceFormat: PriceFormat | undefined;
  const toPrice = (b: Bar) => (type === 'line' || type === 'area' ? close(b) : ohlc(b));
  const priceStyles = () => ({
    candles: colours.candles,
    bars: { upColor: colours.candles.upColor, downColor: colours.candles.downColor },
    line: { color: colours.line, lineWidth: 2 as const },
    area: {
      lineColor: colours.line,
      topColor: colours.area,
      bottomColor: 'transparent',
      lineWidth: 2 as const,
    },
  });
  const addPrice = (): Split => {
    const styles = priceStyles();
    if (type === 'bars') return addSplit(chart, BarSeries, styles.bars);
    if (type === 'line') return addSplit(chart, LineSeries, styles.line, 0, true);
    if (type === 'area') return addSplit(chart, AreaSeries, styles.area, 0, true);
    return addSplit(chart, CandlestickSeries, styles.candles);
  };
  let stale = false;
  // The muted text colour while stale; otherwise the newest bar's, the library's default.
  const dimPriceLine = () => series.applyOptions({ priceLineColor: stale ? colours.level : '' });
  let series = addPrice();
  let percent = false;
  // A Volume indicator replaces the volume under the price, so it is not drawn twice.
  const replaced = indicators.some((ind) => Object.values(ind.kinds ?? {}).includes('volume'));
  const showVolume = (shown: boolean) => {
    shown &&= !replaced;
    volume.applyOptions({ visible: shown });
    series.priceScale().applyOptions({ scaleMargins: { top: 0.1, bottom: shown ? 0.25 : 0.1 } });
  };
  showVolume(view.volume);
  const levels: IPriceLine[] = [];
  const lines = new Map<
    string,
    { output: string; kind: OutputKind; shift: number; series: Split }[]
  >();
  // Each indicator's place in the palette.
  const hues = new Map<string, number>();
  const hue = (i: number) => colours.series[i % colours.series.length] as string;
  // What the series show, kept to merge older pages and reloads into.
  let bars: Bar[] = [];
  let painted = false;
  const points = new Map<string, IndicatorPoint[]>();
  let gaps: Gap[] = [];
  const addGaps = (more: Gap[] = []) => {
    const known = new Set(gaps.map((g) => g.from));
    gaps = [...gaps, ...more.filter((g) => !known.has(g.from))].sort((a, b) => a.from - b.from);
  };
  // A line joins its points across whitespace, so the last point before a gap draws
  // the segment over the gap with hide: in Lightweight Charts a point's colour is that
  // of the segment from it to the next.
  const broken = <T extends { t: number }, D extends object>(
    items: readonly T[],
    data: (x: T) => D,
    hide: object,
  ) => {
    const out: D[] = [];
    let g = 0;
    let last = -1; // the last point with a value
    for (const [i, x] of items.entries()) {
      for (; g < gaps.length && (gaps[g] as Gap).from < x.t; g++)
        if (i > 0 && last >= 0 && (gaps[g] as Gap).from > (items[i - 1] as T).t)
          out[last] = { ...(out[last] as D), ...hide };
      const d = data(x);
      if ('value' in d || 'close' in d) last = out.length;
      out.push(d);
    }
    return out;
  };
  const hidden = 'transparent';
  const hideLine = { color: hidden };
  const hidePrice = () =>
    type === 'line'
      ? hideLine
      : type === 'area'
        ? { lineColor: hidden, topColor: hidden, bottomColor: hidden }
        : {};
  let panes = 1;
  const paneOf = new Map<string, number>();
  for (const [i, ind] of indicators.entries()) {
    const pane = ind.pane === 'separate' ? panes++ : 0;
    paneOf.set(ind.key, pane);
    const { range } = ind;
    hues.set(ind.key, i);
    const outputs = ind.outputs.map((output) => {
      // A kind from a newer server draws as a line.
      const kind = outputKinds.find((k) => k === ind.kinds?.[output]) ?? 'line';
      const common = {
        priceLineVisible: false,
        ...(range && {
          autoscaleInfoProvider: () => ({
            priceRange: { minValue: range[0], maxValue: range[1] },
          }),
        }),
      };
      const series: Split =
        kind === 'histogram' || kind === 'volume'
          ? addSplit(
              chart,
              HistogramSeries,
              { ...common, ...(kind === 'volume' && { priceFormat: { type: 'volume' as const } }) },
              pane,
            )
          : addSplit(
              chart,
              LineSeries,
              {
                ...common,
                color: hue(i),
                // A channel's bands are thinner than its middle line.
                lineWidth: ind.outputs.length > 1 && output !== 'middle' ? 1 : 2,
                ...(kind === 'dots' && {
                  lineVisible: false,
                  pointMarkersVisible: true,
                  pointMarkersRadius: 2,
                }),
              },
              pane,
              true,
            );
      return { output, kind, shift: ind.shifts?.[output] ?? 0, series };
    });
    // The default margins would label values outside a fixed range, such as 120 for RSI.
    if (range)
      outputs[0]?.series.priceScale().applyOptions({ scaleMargins: { top: 0.05, bottom: 0.05 } });
    for (const price of ind.levels) {
      const level = outputs[0]?.series.createPriceLine({
        price,
        color: colours.level,
        lineStyle: 2,
        axisLabelVisible: true,
      });
      if (level) levels.push(level);
    }
    lines.set(ind.key, outputs);
    points.set(ind.key, []);
  }
  // The time of the bar shift bars from the one opening at t, counting past the newest bar
  // at the bar length; null where there is no such bar.
  const shifted = (t: number, shift: number) => {
    if (!shift) return t;
    const i = indexOfTime(bars, t);
    const j = i + shift;
    if (i < 0 || j < 0) return null;
    const last = bars.at(-1) as Bar;
    return j < bars.length ? (bars[j] as Bar).t : last.t + (j - bars.length + 1) * barMs;
  };
  const toSeries = (o: { output: string; kind: OutputKind; shift: number }, p: IndicatorPoint) => {
    const t = shifted(p.t, o.shift);
    if (t === null) return null;
    const value = p.values[o.output];
    if (value == null) return { time: time(t) };
    if (o.kind === 'histogram')
      return { time: time(t), value, color: value < 0 ? colours.volume.down : colours.volume.up };
    if (o.kind === 'volume') {
      const b = bars[indexOfTime(bars, p.t)];
      return {
        time: time(t),
        value,
        color: b && b.c < b.o ? colours.volume.down : colours.volume.up,
      };
    }
    return { time: time(t), value };
  };
  const drawIndicator = (key: string) => {
    const shown = points.get(key) ?? [];
    for (const o of lines.get(key) ?? []) {
      if (o.kind === 'line') {
        const moved = shown.flatMap((p) => {
          const t = shifted(p.t, o.shift);
          return t === null ? [] : [{ t, values: p.values }];
        });
        o.series.setData(broken(moved, (p) => toLine(p, o.output), hideLine));
      } else o.series.setData(shown.flatMap((p) => toSeries(o, p) ?? []));
    }
  };
  // Drawn where they are from the bars, or in their colours.
  const fromBars = [...lines]
    .filter(([, outputs]) => outputs.some((o) => o.shift || o.kind === 'volume'))
    .map(([key]) => key);
  // Full height on a scale of its own, one bar wide where each gap starts.
  const band = chart.addSeries(HistogramSeries, {
    priceScaleId: 'gaps',
    color: colours.gap,
    lastValueVisible: false,
    priceLineVisible: false,
    autoscaleInfoProvider: () => ({ priceRange: { minValue: 0, maxValue: 1 } }),
  });
  band.priceScale().applyOptions({ scaleMargins: { top: 0, bottom: 0 } });
  // The time scale's slots: one per bar and one per gap drawn.
  let slots = 0;
  let gapSlots: number[] = [];
  let times: number[] | undefined;
  const slotTimes = () => {
    times ??= [...bars.map((b) => b.t), ...gapSlots].sort((a, b) => a - b);
    return times;
  };
  const drawBars = () => {
    series.setData(broken(bars, toPrice, hidePrice()));
    volume.setData(bars.map(toVolume));
    const first = bars[0]?.t ?? 0;
    const last = bars.at(-1)?.t ?? 0;
    const shownGaps = gaps.filter((g) => first < g.from && g.from < last);
    band.setData(shownGaps.map((g) => ({ time: time(g.from), value: 1 })));
    slots = bars.length + shownGaps.length;
    gapSlots = shownGaps.map((g) => g.from);
    times = undefined;
    for (const key of fromBars) drawIndicator(key);
  };
  // The open time under the crosshair, undefined when it is off the chart.
  let hovered: number | undefined;
  let onReadout: (readout: Readout | undefined) => void = () => {};
  const readout = (): Readout | undefined => {
    const i = hovered === undefined ? bars.length - 1 : indexOfTime(bars, hovered);
    const bar = bars[i];
    // On a band, or on the bar either side of it.
    const gap =
      hovered === undefined
        ? undefined
        : gaps.find((g) =>
            bar
              ? (bars[i - 1]?.t ?? bar.t) < g.from && g.from < (bars[i + 1]?.t ?? bar.t)
              : g.from === hovered,
          );
    if (!bar && !gap) return undefined;
    // Each pane after the first sits below a separator 1 pixel high.
    const tops = [0];
    for (const p of chart.panes()) tops.push((tops.at(-1) as number) + p.getHeight() + 1);
    return {
      bar,
      gap,
      previousClose: bars[i - 1]?.c,
      indicators: [...points].map(([key, shown]) => ({
        key,
        color: hue(hues.get(key) ?? 0),
        // Each output's value as drawn at the bar, from the bar it is shifted from.
        values: Object.fromEntries(
          (lines.get(key) ?? []).map((o) => {
            const from = bar && bars[i - o.shift];
            return [
              o.output,
              (from && shown[indexOfTime(shown, from.t)]?.values[o.output]) ?? null,
            ];
          }),
        ),
        top: paneOf.get(key) ? tops[paneOf.get(key) as number] : undefined,
      })),
    };
  };
  const changed = () => onReadout(readout());
  // A resize moves the panes below the first.
  const resized = new ResizeObserver(changed);
  resized.observe(el);
  let onCrosshair: (t: number | undefined) => void = () => {};
  chart.subscribeCrosshairMove((param) => {
    hovered = param.time === undefined ? undefined : (param.time as number) * 1000;
    changed();
    onCrosshair(hovered);
  });
  const overlays = new Set<OverlayPrimitive>();
  // The candles keep most of the height.
  chart.panes()[0]?.setStretchFactor(3);
  const unwatch = watchTheme(() => {
    colours = chartTheme();
    chart.applyOptions(colours.chart);
    series.applyOptions(priceStyles()[type]);
    dimPriceLine();
    volume.setData(bars.map(toVolume));
    band.applyOptions({ color: colours.gap });
    for (const level of levels) level.applyOptions({ color: colours.level });
    for (const [key, outputs] of lines) {
      const color = hue(hues.get(key) ?? 0);
      for (const { series } of outputs) series.applyOptions({ color });
      drawIndicator(key);
    }
    for (const o of overlays) o.request?.();
    changed();
  });
  const timeScale = chart.timeScale();
  return {
    setData: (page, pageGaps) => {
      bars = replaceFrom(bars, page);
      addGaps(pageGaps);
      drawBars();
      changed();
      if (!painted && bars.length > 0) {
        painted = true;
        markFrame(firstPaintMark);
      }
    },
    update: (b, historical) => {
      const n = bars.length;
      upsert(bars, b);
      if (bars.length !== n) {
        times = undefined;
        for (const key of fromBars) drawIndicator(key);
      }
      series.update(toPrice(b), historical);
      volume.update(toVolume(b), historical);
      changed();
      if (!painted) {
        painted = true;
        markFrame(firstPaintMark);
      }
      performance.clearMarks(liveMark);
      markFrame(liveMark);
    },
    setIndicator: (key, page) => {
      if (!points.has(key)) return;
      points.set(key, replaceFrom(points.get(key) ?? [], page));
      drawIndicator(key);
      changed();
    },
    updateIndicator: (key, point, historical) => {
      const shown = points.get(key);
      if (!shown) return;
      const n = shown.length;
      upsert(shown, point);
      const outputs = lines.get(key) ?? [];
      // A new point moves where the shifted ones are drawn.
      if (shown.length !== n && outputs.some((o) => o.shift)) drawIndicator(key);
      else
        for (const o of outputs) {
          const data = toSeries(o, point);
          if (data) o.series.update(data, historical);
        }
      changed();
    },
    prepend: (older, olderPoints, olderGaps) => {
      const merged = prependOlder(bars, older);
      if (merged.length === bars.length) return;
      const view = timeScale.getVisibleLogicalRange();
      const before = slots;
      bars = merged;
      addGaps(olderGaps);
      drawBars();
      const added = slots - before;
      for (const key of points.keys()) {
        points.set(key, prependOlder(points.get(key) ?? [], olderPoints[key] ?? []));
        drawIndicator(key);
      }
      if (view) timeScale.setVisibleLogicalRange({ from: view.from + added, to: view.to + added });
      changed();
    },
    clear: () => {
      bars = [];
      gaps = [];
      times = undefined;
      for (const key of points.keys()) points.set(key, []);
    },
    setTickSize: (tick) => {
      const decimals = decimalsFromTick(tick);
      priceFormat = {
        type: 'custom',
        formatter: (price: number) => formatPrice(price, decimals),
        minMove: tick,
      };
      series.applyOptions({ priceFormat });
      for (const ind of indicators) {
        if (ind.range) continue;
        for (const { kind, series } of lines.get(ind.key) ?? [])
          if (kind !== 'volume') series.applyOptions({ priceFormat });
      }
      changed();
    },
    setType: (next) => {
      if (next === type) return;
      series.remove();
      type = next;
      series = addPrice();
      series.setWhole(percent);
      // Above the volume's two series, below the indicators, as when the chart was made.
      series.setSeriesOrder(2);
      if (priceFormat) series.applyOptions({ priceFormat });
      dimPriceLine();
      showVolume(volume.options().visible);
      series.setData(broken(bars, toPrice, hidePrice()));
    },
    setVolume: showVolume,
    setScale: (mode, key) => {
      const pane = key === undefined ? 0 : paneOf.get(key);
      const splits = [
        ...(key === undefined ? [series] : []),
        ...[...lines]
          .filter(([k]) => paneOf.get(k) === pane)
          .flatMap(([, o]) => o.map((l) => l.series)),
      ];
      if (key === undefined) percent = mode === 'percent';
      for (const s of splits) s.setWhole(mode === 'percent');
      splits[0]?.priceScale().applyOptions({ mode: scaleModes[mode] });
    },
    setStale: (next) => {
      stale = next;
      dimPriceLine();
    },
    timeToX: (t) => {
      const logical = timeToLogical(slotTimes(), t, barMs);
      if (logical === null) return null;
      // logicalToCoordinate gives 0 for a fractional index (5.3), but the mapping is
      // linear, so interpolate between the whole indexes around it.
      const i = Math.floor(logical);
      const x0 = timeScale.logicalToCoordinate(i as Logical);
      const x1 = timeScale.logicalToCoordinate((i + 1) as Logical);
      return x0 === null || x1 === null ? null : x0 + (logical - i) * (x1 - x0);
    },
    xToTime: (x) => {
      // coordinateToLogical rounds up to a whole index, which would snap anchors to bars.
      const i = timeScale.coordinateToLogical(x);
      if (i === null) return null;
      const xi = timeScale.logicalToCoordinate(i);
      const next = timeScale.logicalToCoordinate((i + 1) as Logical);
      if (xi === null || next === null || next === xi) return null;
      return logicalToTime(slotTimes(), i + (x - xi) / (next - xi), barMs);
    },
    priceToY: (p) => series.priceToCoordinate(p),
    yToPrice: (y) => series.coordinateToPrice(y),
    paneSize: () => ({ width: timeScale.width(), height: chart.panes()[0]?.getHeight() ?? 0 }),
    screenshot: () => chart.takeScreenshot(true, false),
    addOverlay: (overlay) => {
      const primitive = new OverlayPrimitive(overlay);
      // On the gap band, the price pane's last series, so drawings are drawn over every
      // series; a pane primitive's zOrder is ignored (5.3) and draws under them.
      band.attachPrimitive(primitive);
      overlays.add(primitive);
      return () => {
        band.detachPrimitive(primitive);
        overlays.delete(primitive);
      };
    },
    redraw: () => {
      for (const o of overlays) o.request?.();
    },
    setPanZoom: (enabled) => chart.applyOptions({ handleScroll: enabled, handleScale: enabled }),
    palette: () => ({
      ink: colours.line,
      series: colours.series,
      warning: colours.warning,
      background: colours.chart.layout.background.color,
      font: colours.chart.layout.fontFamily,
      up: colours.candles.upColor,
      down: colours.candles.downColor,
    }),
    bars: () => bars,
    nearStart: () => {
      const view = timeScale.getVisibleLogicalRange();
      return !view || view.from < nearStartBars;
    },
    onViewChange: (f) => timeScale.subscribeVisibleLogicalRangeChange(f),
    view: () => {
      const view = timeScale.getVisibleLogicalRange();
      if (!view) return null;
      const from = logicalToTime(slotTimes(), view.from, barMs);
      const to = logicalToTime(slotTimes(), view.to, barMs);
      return from === null || to === null ? null : { from: Math.round(from), to: Math.round(to) };
    },
    setView: ({ from, to }) => {
      const a = timeToLogical(slotTimes(), from, barMs);
      const b = timeToLogical(slotTimes(), to, barMs);
      if (a !== null && b !== null)
        timeScale.setVisibleLogicalRange({ from: a as Logical, to: b as Logical });
    },
    resetView: () => timeScale.resetTimeScale(),
    indicatorPoints: (key) => points.get(key) ?? [],
    onReadout: (f) => {
      onReadout = f;
      changed();
    },
    onCrosshair: (f) => {
      onCrosshair = f;
    },
    setCrosshair: (t) => {
      const bar = t === undefined ? undefined : bars[indexAtOrBefore(bars, t)];
      if (bar) series.setCrosshair(bar.c, time(bar.t));
      else chart.clearCrosshairPosition();
    },
    destroy: () => {
      resized.disconnect();
      unwatch();
      chart.remove();
    },
  };
}
