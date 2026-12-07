// SPDX-License-Identifier: AGPL-3.0-only

import {
  CandlestickSeries,
  ColorType,
  createChart,
  type IPriceLine,
  type ISeriesApi,
  LineSeries,
  type PriceFormat,
  type UTCTimestamp,
} from 'lightweight-charts';
import { decimalsFromTick } from '../../lib/format';
import { prependOlder, replaceFrom, upsert } from '../model/bars';

export interface Bar {
  t: number; // open time, Unix ms UTC
  o: number;
  h: number;
  l: number;
  c: number;
  rev?: number;
}

/** An indicator drawn as one line per output. */
export interface IndicatorLines {
  key: string;
  outputs: string[];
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

export interface CandleChart {
  /** Replaces the bars from the first one given on, keeping older ones. */
  setData(bars: Bar[]): void;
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
  prepend(bars: Bar[], points: Record<string, IndicatorPoint[]>): void;
  /** Forgets the bars and indicator values shown, so the next setData and setIndicator replace them all. */
  clear(): void;
  /**
   * Shows prices with the tick size's decimals and steps, on the price axis and line and
   * for indicators in price units: those without a fixed range.
   */
  setTickSize(tick: number): void;
  /** The bars shown, oldest first. */
  bars(): readonly Bar[];
  /** Whether the view reaches within a few bars of the oldest, or there are none. */
  nearStart(): boolean;
  /** Calls f whenever the user pans or zooms, and when the bars change. */
  onViewChange(f: () => void): void;
  destroy(): void;
}

// How close to the oldest bar the view must come for older bars to be wanted.
const nearStartBars = 50;

// The light tokens, for environments without styles.
const seriesFallback = ['#703dc6', '#998700', '#008a99', '#a82795', '#16181b', '#542467'];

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

const toLW = (b: Bar) => ({ time: time(b.t), open: b.o, high: b.h, low: b.l, close: b.c });

// A null value is a whitespace point, so the line has a gap instead of a fall to 0.
const toLine = (p: IndicatorPoint, output: string) => {
  const value = p.values[output];
  return value == null ? { time: time(p.t) } : { time: time(p.t), value };
};

export function createCandleChart(el: HTMLElement, indicators: IndicatorLines[] = []): CandleChart {
  let colours = chartTheme();
  const chart = createChart(el, {
    ...colours.chart,
    autoSize: true,
    timeScale: { ...colours.chart.timeScale, timeVisible: true },
  });
  const series = chart.addSeries(CandlestickSeries, colours.candles);
  const levels: IPriceLine[] = [];
  const lines = new Map<string, { output: string; series: ISeriesApi<'Line'> }[]>();
  // Each indicator's place in the palette.
  const hues = new Map<string, number>();
  const hue = (i: number) => colours.series[i % colours.series.length] as string;
  // What the series show, kept to merge older pages and reloads into.
  let bars: Bar[] = [];
  const points = new Map<string, IndicatorPoint[]>();
  let panes = 1;
  for (const [i, ind] of indicators.entries()) {
    const pane = ind.pane === 'separate' ? panes++ : 0;
    const { range } = ind;
    hues.set(ind.key, i);
    const outputs = ind.outputs.map((output) => {
      const line = chart.addSeries(
        LineSeries,
        {
          color: hue(i),
          // A channel's bands are thinner than its middle line.
          lineWidth: ind.outputs.length > 1 && output !== 'middle' ? 1 : 2,
          priceLineVisible: false,
          ...(range && {
            autoscaleInfoProvider: () => ({
              priceRange: { minValue: range[0], maxValue: range[1] },
            }),
          }),
        },
        pane,
      );
      return { output, series: line };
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
  const drawIndicator = (key: string) => {
    const shown = points.get(key) ?? [];
    for (const { output, series } of lines.get(key) ?? [])
      series.setData(shown.map((p) => toLine(p, output)));
  };
  // The candles keep most of the height.
  chart.panes()[0]?.setStretchFactor(3);
  const unwatch = watchTheme(() => {
    colours = chartTheme();
    chart.applyOptions(colours.chart);
    series.applyOptions(colours.candles);
    for (const level of levels) level.applyOptions({ color: colours.level });
    for (const [key, outputs] of lines) {
      const color = hue(hues.get(key) ?? 0);
      for (const { series } of outputs) series.applyOptions({ color });
    }
  });
  const timeScale = chart.timeScale();
  return {
    setData: (page) => {
      bars = replaceFrom(bars, page);
      series.setData(bars.map(toLW));
    },
    update: (b, historical) => {
      upsert(bars, b);
      series.update(toLW(b), historical);
    },
    setIndicator: (key, page) => {
      if (!points.has(key)) return;
      points.set(key, replaceFrom(points.get(key) ?? [], page));
      drawIndicator(key);
    },
    updateIndicator: (key, point, historical) => {
      const shown = points.get(key);
      if (!shown) return;
      upsert(shown, point);
      for (const { output, series } of lines.get(key) ?? [])
        series.update(toLine(point, output), historical);
    },
    prepend: (older, olderPoints) => {
      const merged = prependOlder(bars, older);
      const added = merged.length - bars.length;
      if (added === 0) return;
      const view = timeScale.getVisibleLogicalRange();
      bars = merged;
      series.setData(bars.map(toLW));
      for (const key of points.keys()) {
        points.set(key, prependOlder(points.get(key) ?? [], olderPoints[key] ?? []));
        drawIndicator(key);
      }
      if (view) timeScale.setVisibleLogicalRange({ from: view.from + added, to: view.to + added });
    },
    clear: () => {
      bars = [];
      for (const key of points.keys()) points.set(key, []);
    },
    setTickSize: (tick) => {
      const priceFormat: PriceFormat = {
        type: 'price',
        precision: decimalsFromTick(tick),
        minMove: tick,
      };
      series.applyOptions({ priceFormat });
      for (const ind of indicators) {
        if (ind.range) continue;
        for (const { series } of lines.get(ind.key) ?? []) series.applyOptions({ priceFormat });
      }
    },
    bars: () => bars,
    nearStart: () => {
      const view = timeScale.getVisibleLogicalRange();
      return !view || view.from < nearStartBars;
    },
    onViewChange: (f) => timeScale.subscribeVisibleLogicalRangeChange(f),
    destroy: () => {
      unwatch();
      chart.remove();
    },
  };
}
