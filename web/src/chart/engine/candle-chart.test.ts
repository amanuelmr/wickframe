// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  chartTheme,
  createCandleChart,
  firstPaintMark,
  liveMark,
  type OutputKind,
  type Readout,
} from './candle-chart';

// Lightweight Charts draws on a canvas, which jsdom lacks; this records what the engine asks of it.
const lwc = vi.hoisted(() => {
  type Series = {
    type: string;
    options: Record<string, unknown>;
    pane: number;
    data: { time: number }[];
    removed: boolean;
    order?: number;
  };
  // The engine draws each series but the gap band as two, the newest points and then the rest;
  // series joins them back into what is drawn, with the newest's options.
  const joined = (raw: Series[]) => {
    const out: Series[] = [];
    for (let i = 0; i < raw.length; i++) {
      const newest = raw[i] as Series;
      if (newest.options.priceScaleId === 'gaps') {
        out.push(newest);
        continue;
      }
      const rest = raw[++i] as Series;
      out.push({
        type: newest.type,
        pane: newest.pane,
        get options() {
          return newest.options;
        },
        get data() {
          const later = new Set(newest.data.map((p) => p.time));
          return [...rest.data.filter((p) => !later.has(p.time)), ...newest.data];
        },
        get order() {
          return rest.order;
        },
        get removed() {
          return rest.removed;
        },
      } as Series);
    }
    return out;
  };
  const state = {
    raw: [] as Series[],
    get series() {
      return joined(state.raw);
    },
    set series(raw: Series[]) {
      state.raw = raw;
      state.priceLines = [];
    },
    // The library draws a series' price lines only while it has data.
    priceLines: [] as { price: unknown; on: Series }[],
    range: null as { from: number; to: number } | null,
    crosshair: (_: { time?: number }) => {},
    // Each pane's price scales' options, by pane and scale id.
    scales: {} as Record<string, Record<string, unknown>>,
  };
  const fakeSeries = (type: string, options: Record<string, unknown>, pane = 0) => {
    const s: Series = { type, options: { ...options }, pane, data: [], removed: false };
    state.raw.push(s);
    return {
      s,
      options: () => s.options,
      setSeriesOrder: (order: number) => {
        s.order = order;
      },
      seriesOrder: () => s.order ?? state.raw.indexOf(s),
      setData: (data: { time: number }[]) => {
        s.data = [...data];
      },
      update: (point: { time: number }, historical?: boolean) => {
        // As the library does, refuse an older time unless it is a historical update.
        if (!historical && point.time < (s.data.at(-1)?.time ?? point.time))
          throw new Error('Cannot update oldest data');
        const i = s.data.findIndex((p) => p.time === point.time);
        if (historical && i < 0) throw new Error('Cannot update non-existing data point');
        if (i < 0) s.data.push(point);
        else s.data[i] = point;
      },
      applyOptions: (o: Record<string, unknown>) => Object.assign(s.options, o),
      priceScale: () => ({
        applyOptions: (o: Record<string, unknown>) => {
          const id = `${s.pane}:${(s.options.priceScaleId as string | undefined) ?? 'right'}`;
          state.scales[id] = { ...state.scales[id], ...o };
        },
      }),
      createPriceLine: (o: Record<string, unknown>) => {
        state.priceLines.push({ price: o.price, on: s });
        return { options: o, applyOptions() {} };
      },
      // As the library does, map prices only on a series with data, here 1 px a unit.
      priceToCoordinate: (p: number) => (s.data.length ? 500 - p : null),
      coordinateToPrice: (y: number) => (s.data.length ? 500 - y : null),
    };
  };
  const createChart = () => ({
    addSeries: (def: string, options: Record<string, unknown>, pane?: number) =>
      fakeSeries(def, options, pane),
    subscribeCrosshairMove: (f: (param: { time?: number }) => void) => {
      state.crosshair = f;
    },
    removeSeries: (series: { s: Series }) => {
      series.s.removed = true;
    },
    panes: () => [{ setStretchFactor() {}, getHeight: () => 300 }],
    timeScale: () => ({
      // As in 5.3: 10 px a slot, whole indexes only, 0 for a fractional one, and
      // a coordinate rounded up to a whole index.
      logicalToCoordinate: (i: number) => (Number.isInteger(i) ? i * 10 : 0),
      coordinateToLogical: (x: number) => Math.ceil(x / 10),
      getVisibleLogicalRange: () => state.range,
      setVisibleLogicalRange: (range: { from: number; to: number }) => {
        state.range = { ...range };
      },
      subscribeVisibleLogicalRangeChange() {},
    }),
    applyOptions() {},
    remove() {},
  });
  return { state, createChart };
});

vi.mock('lightweight-charts', () => ({
  createChart: lwc.createChart,
  CandlestickSeries: 'Candlestick',
  BarSeries: 'Bar',
  LineSeries: 'Line',
  AreaSeries: 'Area',
  HistogramSeries: 'Histogram',
  ColorType: { Solid: 'solid' },
  PriceScaleMode: { Normal: 0, Logarithmic: 1, Percentage: 2 },
}));
// jsdom has none.
vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    disconnect() {}
  },
);

describe('chartTheme', () => {
  afterEach(() => document.documentElement.removeAttribute('style'));

  it('reads the chart colours from the design tokens', () => {
    const root = document.documentElement.style;
    root.setProperty('--chart-background', '#14171b');
    root.setProperty('--chart-up', '#2fb67c');
    root.setProperty('--chart-down', '#ef5b5b');
    root.setProperty('--chart-series-1', '#ad8dfd');

    const t = chartTheme();

    expect(t.chart.layout.background.color).toBe('#14171b');
    expect(t.candles.upColor).toBe('#2fb67c');
    expect(t.candles.wickDownColor).toBe('#ef5b5b');
    expect(t.series[0]).toBe('#ad8dfd');
  });

  it('falls back to the light tokens when no styles are loaded', () => {
    const t = chartTheme();

    expect(t.chart.layout.background.color).toBe('#ffffff');
    expect(t.candles.upColor).toBe('#12945c');
    expect(t.level).toBe('#585f67');
    expect(t.series).toHaveLength(6);
  });
});

describe('createCandleChart', () => {
  afterEach(() => {
    lwc.state.series = [];
  });

  it('marks the frame that draws the first bars once, and only the latest live update', () => {
    const frame = globalThis.requestAnimationFrame;
    vi.stubGlobal('requestAnimationFrame', (draw: FrameRequestCallback) => {
      draw(0);
      return 0;
    });
    performance.clearMarks();
    const marks = (name: string) => performance.getEntriesByName(name, 'mark').length;
    const bar = (t: number) => ({ t, o: 1, h: 2, l: 0.5, c: 1.5, v: 3, rev: 0 });
    const chart = createCandleChart(document.createElement('div'));

    chart.setData([]);
    expect(marks(firstPaintMark)).toBe(0);
    chart.setData([bar(60_000)]);
    chart.setData([bar(60_000), bar(120_000)]);
    expect(marks(firstPaintMark)).toBe(1);
    chart.update(bar(180_000));
    chart.update(bar(180_000));
    expect([marks(firstPaintMark), marks(liveMark)]).toEqual([1, 1]);
    vi.stubGlobal('requestAnimationFrame', frame);
  });

  it('draws each indicator in one colour of its own, a channel with thinner bands', () => {
    createCandleChart(document.createElement('div'), [
      { key: 'sma', outputs: ['sma'], pane: 'overlay', levels: [] },
      { key: 'bb', outputs: ['upper', 'middle', 'lower'], pane: 'overlay', levels: [] },
    ]);
    const lines = lwc.state.series.filter((s) => s.type === 'Line').map((s) => s.options);

    const [sma, upper, middle, lower] = lines;
    expect(new Set([upper?.color, middle?.color, lower?.color]).size).toBe(1);
    expect(sma?.color).not.toBe(middle?.color);
    expect([sma?.color, middle?.color]).toEqual(chartTheme().series.slice(0, 2));
    expect([upper?.lineWidth, middle?.lineWidth, lower?.lineWidth]).toEqual([1, 2, 1]);
  });

  it('reads the indicator colours again when the theme changes', async () => {
    createCandleChart(document.createElement('div'), [
      { key: 'bb', outputs: ['upper', 'middle', 'lower'], pane: 'overlay', levels: [] },
    ]);
    document.documentElement.style.setProperty('--chart-series-1', '#ad8dfd');
    document.documentElement.dataset.theme = 'dark';
    await Promise.resolve();

    const lines = lwc.state.series.filter((s) => s.type === 'Line');
    expect(lines.map((s) => s.options.color)).toEqual(['#ad8dfd', '#ad8dfd', '#ad8dfd']);
    document.documentElement.removeAttribute('style');
    delete document.documentElement.dataset.theme;
  });
});

describe('setTickSize', () => {
  afterEach(() => {
    lwc.state.series = [];
  });

  it('shows prices and price-unit indicators to the tick size, and a fixed range as it was', () => {
    const chart = createCandleChart(document.createElement('div'), [
      { key: 'sma', outputs: ['sma'], pane: 'overlay', levels: [] },
      { key: 'rsi', outputs: ['rsi'], pane: 'separate', levels: [70, 30], range: [0, 100] },
    ]);
    chart.setTickSize(0.5);

    const [, price, sma, rsi] = lwc.state.series.map((s) => s.options.priceFormat);
    expect(price).toMatchObject({ type: 'custom', minMove: 0.5 });
    expect((price as { formatter: (p: number) => string }).formatter(65000)).toBe('65,000.0');
    expect(sma).toEqual(price);
    expect(rsi).toBeUndefined();
  });
});

const bar = (i: number, o: number, c: number, v = 10) => ({
  t: i * 60_000,
  o,
  h: Math.max(o, c),
  l: Math.min(o, c),
  c,
  v,
});
const shown = (type: string) => lwc.state.series.filter((s) => s.type === type && !s.removed);

describe('chart types and volume', () => {
  afterEach(() => {
    lwc.state.series = [];
    lwc.state.range = null;
  });

  it('switches type keeping the bars, the view and the price format, and follows live bars after', () => {
    const chart = createCandleChart(document.createElement('div'));
    chart.setTickSize(0.5);
    chart.setData([bar(1, 10, 11), bar(2, 11, 9)]);
    lwc.state.range = { from: 0.5, to: 1.5 };

    chart.setType('area');
    chart.update(bar(3, 9, 12));

    expect(shown('Candlestick')).toHaveLength(0);
    const [area] = shown('Area');
    expect(area?.data).toEqual([
      { time: 60, value: 11 },
      { time: 120, value: 9 },
      { time: 180, value: 12 },
    ]);
    expect(area?.options.priceFormat).toMatchObject({ type: 'custom', minMove: 0.5 });
    expect(area?.order).toBe(2);
    expect(lwc.state.range).toEqual({ from: 0.5, to: 1.5 });
    expect(chart.bars()).toHaveLength(3);

    chart.setType('bars');
    expect(shown('Bar')[0]?.data).toHaveLength(3);
    expect(shown('Bar')[0]?.data[2]).toEqual({ time: 180, open: 9, high: 12, low: 9, close: 12 });
  });

  it('scales the price pane and an indicator’s own pane apart, leaving the volume linear', () => {
    lwc.state.scales = {};
    const chart = createCandleChart(document.createElement('div'), [
      { key: 'rsi', outputs: ['rsi'], pane: 'separate', levels: [], range: [0, 100] },
    ]);
    chart.setScale('log');
    chart.setScale('percent', 'rsi');
    expect(lwc.state.scales['0:right']?.mode).toBe(1);
    expect(lwc.state.scales['1:right']?.mode).toBe(2);
    expect(lwc.state.scales['0:volume']?.mode).toBeUndefined();
    chart.setScale('linear');
    expect(lwc.state.scales['0:right']?.mode).toBe(0);
    chart.setScale('log', 'unknown');
  });

  it('in percent keeps each series of the pane whole, as the library takes a percentage from each series’ own first point', () => {
    const chart = createCandleChart(
      document.createElement('div'),
      [
        { key: 'sma', outputs: ['sma'], pane: 'overlay', levels: [] },
        { key: 'rsi', outputs: ['rsi'], pane: 'separate', levels: [] },
      ],
      { type: 'line', volume: true },
    );
    const at = (i: number) => ({ t: i * 60_000, values: { sma: i, rsi: i } });
    chart.setData([bar(1, 10, 11), bar(2, 11, 9), bar(3, 9, 10)]);
    chart.setIndicator('sma', [at(1), at(2), at(3)]);
    chart.setIndicator('rsi', [at(1), at(2), at(3)]);
    const longest = (pane: number) =>
      lwc.state.raw
        .filter((s) => s.type === 'Line' && s.pane === pane && !s.removed)
        .map((s) => s.data.length)
        .sort();
    expect(longest(0)).toEqual([2, 2, 2, 2]);

    chart.setScale('percent');
    chart.update(bar(4, 10, 12));
    expect(longest(0)).toEqual([0, 0, 3, 4]);
    expect(longest(1)).toEqual([2, 2]);
    chart.setType('area');
    expect(lwc.state.raw.filter((s) => s.type === 'Area').map((s) => s.data.length)).toEqual([
      4, 0,
    ]);

    chart.setScale('percent', 'rsi');
    expect(longest(1)).toEqual([0, 3]);
    chart.setScale('linear');
    expect(longest(0)).toEqual([2, 2]);
    expect(lwc.state.raw.filter((s) => s.type === 'Area').map((s) => s.data.length)).toEqual([
      2, 3,
    ]);
  });

  it('draws live updates in a series of their own, which the rest takes over every 100 bars', () => {
    const chart = createCandleChart(document.createElement('div'), [], {
      type: 'line',
      volume: true,
    });
    chart.setData([bar(1, 10, 11), bar(2, 11, 9)]);
    const [newest, rest] = lwc.state.raw.filter((s) => s.type === 'Line');
    const volume = lwc.state.raw.filter((s) => s.options.priceScaleId === 'volume');

    chart.update(bar(2, 11, 12));
    chart.update(bar(3, 12, 13));
    expect(rest?.data).toEqual([{ time: 60, value: 11 }]);
    expect(newest?.data).toEqual([
      { time: 60, value: 11 },
      { time: 120, value: 12 },
      { time: 180, value: 13 },
    ]);
    expect(volume[0]?.data.map((p) => p.time)).toEqual([120, 180]);

    chart.update(bar(1, 10, 8), true);
    chart.update(bar(2, 11, 14), true);
    expect(rest?.data).toEqual([{ time: 60, value: 8 }]);
    expect(newest?.data.slice(0, 2)).toEqual([
      { time: 60, value: 8 },
      { time: 120, value: 14 },
    ]);
    expect(() => chart.update(bar(0, 10, 9), true)).toThrow();
    expect(rest?.options).toMatchObject({ lastValueVisible: false, priceLineVisible: false });
    expect(newest?.options).not.toHaveProperty('lastValueVisible');

    for (let i = 4; i <= 101; i++) chart.update(bar(i, 13, 13));
    expect(rest?.data).toHaveLength(1);
    chart.update(bar(102, 13, 14));
    expect(rest?.data).toHaveLength(101);
    expect(rest?.data[1]).toEqual({ time: 120, value: 14 });
    expect(newest?.data).toEqual([
      { time: 101 * 60, value: 13 },
      { time: 102 * 60, value: 14 },
    ]);
  });

  it('maps prices and draws level lines with no bars before the newest', () => {
    const chart = createCandleChart(document.createElement('div'), [
      { key: 'rsi', outputs: ['rsi'], pane: 'separate', levels: [70, 30], range: [0, 100] },
    ]);
    const drawnLevels = () =>
      lwc.state.priceLines.filter((l) => l.on.data.length > 0).map((l) => l.price);
    expect(chart.priceToY(10)).toBeNull();
    expect(chart.yToPrice(490)).toBeNull();
    expect(drawnLevels()).toEqual([]);

    chart.setData([bar(1, 10, 11)]);
    chart.setIndicator('rsi', [{ t: 60_000, values: { rsi: 55 } }]);
    expect(chart.priceToY(10)).toBe(490);
    expect(chart.yToPrice(490)).toBe(10);
    expect(drawnLevels()).toEqual([70, 30]);
  });

  it('dims the price line while stale, in any type, until it is not', () => {
    const chart = createCandleChart(document.createElement('div'));
    chart.setStale(true);
    expect(shown('Candlestick')[0]?.options.priceLineColor).toBe(chartTheme().level);
    chart.setType('line');
    expect(shown('Line')[0]?.options.priceLineColor).toBe(chartTheme().level);
    chart.setStale(false);
    expect(shown('Line')[0]?.options.priceLineColor).toBe('');
  });

  it('draws the volume of each bar in its direction, live bars and corrections too', () => {
    const chart = createCandleChart(document.createElement('div'));
    const { up, down } = chartTheme().volume;
    chart.setData([bar(1, 10, 11, 5), bar(2, 9, 11, 7)]);
    chart.update(bar(3, 9, 12, 2));
    chart.update(bar(3, 9, 8, 4));
    chart.update(bar(1, 10, 9, 6), true);

    const [volume] = shown('Histogram');
    expect(volume?.data).toEqual([
      { time: 60, value: 6, color: down },
      { time: 120, value: 7, color: up },
      { time: 180, value: 4, color: down },
    ]);
    expect(volume?.options.visible).toBe(true);
    chart.setVolume(false);
    expect(volume?.options.visible).toBe(false);
  });
});

describe('the readout', () => {
  afterEach(() => {
    lwc.state.series = [];
  });

  it('shows the newest bar off the chart, the bar under the crosshair on it, and follows live bars', () => {
    const chart = createCandleChart(document.createElement('div'), [
      { key: 'bb', outputs: ['upper', 'middle', 'lower'], pane: 'overlay', levels: [] },
    ]);
    const seen: (Readout | undefined)[] = [];
    chart.onReadout((r) => seen.push(r));
    chart.setData([bar(1, 10, 11), bar(2, 11, 9)]);
    chart.setIndicator('bb', [{ t: 60_000, values: { upper: 12, middle: 10, lower: 8 } }]);
    expect(seen[0]).toBeUndefined(); // no bars yet
    expect(seen.at(-1)).toEqual({
      bar: bar(2, 11, 9),
      previousClose: 11,
      indicators: [
        {
          key: 'bb',
          color: chartTheme().series[0],
          values: { upper: null, middle: null, lower: null },
        },
      ],
    });

    lwc.state.crosshair({ time: 60 });
    expect(seen.at(-1)).toMatchObject({
      bar: bar(1, 10, 11),
      previousClose: undefined,
      indicators: [{ key: 'bb', values: { upper: 12, middle: 10, lower: 8 } }],
    });
    chart.update(bar(1, 10, 13), true); // a correction of the bar under the crosshair
    expect(seen.at(-1)?.bar?.c).toBe(13);

    lwc.state.crosshair({});
    chart.update(bar(3, 9, 12, 4));
    expect(seen.at(-1)).toMatchObject({ bar: bar(3, 9, 12, 4), previousClose: 9 });
  });
});

describe('gaps', () => {
  afterEach(() => {
    lwc.state.series = [];
    lwc.state.range = null;
  });

  it('draws no line across a gap that starts between two bars, and a band over it', () => {
    const chart = createCandleChart(
      document.createElement('div'),
      [{ key: 'sma', outputs: ['sma'], pane: 'overlay', levels: [] }],
      { type: 'line', volume: true },
    );
    const point = (i: number, sma: number | null = i) => ({ t: i * 60_000, values: { sma } });
    const gap = { from: 3 * 60_000, to: 5 * 60_000 };
    const [price, sma] = shown('Line');
    const band = shown('Histogram')[1];

    // Not yet: the gap is before the first bar shown.
    chart.setData([bar(5, 2, 3), bar(6, 3, 4)], [gap]);
    chart.setIndicator('sma', [point(5), point(6)]);
    expect(price?.data).toEqual([
      { time: 300, value: 3 },
      { time: 360, value: 4 },
    ]);
    expect(band?.data).toEqual([]);

    lwc.state.range = { from: 0.5, to: 1.5 };
    chart.prepend([bar(1, 1, 1), bar(2, 1, 2)], { sma: [point(1), point(2, null)] }, [gap]);
    // The older bars and the gap come before the bars in view.
    expect(lwc.state.range).toEqual({ from: 3.5, to: 4.5 });
    // A point's colour is that of the segment from it to the next.
    expect(price?.data).toEqual([
      { time: 60, value: 1 },
      { time: 120, value: 2, color: 'transparent' },
      { time: 300, value: 3 },
      { time: 360, value: 4 },
    ]);
    expect(sma?.data).toEqual([
      { time: 60, value: 1, color: 'transparent' },
      { time: 120 },
      { time: 300, value: 5 },
      { time: 360, value: 6 },
    ]);
    expect(band?.data).toEqual([{ time: 180, value: 1 }]);

    // The readout names the gap on its band and on the bars either side, not further.
    const seen: (Readout | undefined)[] = [];
    chart.onReadout((r) => seen.push(r));
    for (const t of [180, 120, 300, 60, 360]) lwc.state.crosshair({ time: t });
    expect(seen.slice(1).map((r) => [r?.bar?.t, r?.gap])).toEqual([
      [undefined, gap],
      [120_000, gap],
      [300_000, gap],
      [60_000, undefined],
      [360_000, undefined],
    ]);

    // Nothing on the price scale changes: the band has a scale of its own with a fixed
    // range, and the points around the gap keep their values, only their colour differs.
    expect(band?.options).toMatchObject({ priceScaleId: 'gaps' });
    const bandRange = (band?.options.autoscaleInfoProvider as (() => unknown) | undefined)?.();
    expect(bandRange).toEqual({ priceRange: { minValue: 0, maxValue: 1 } });
    const values = (data: object[]) => data.map(({ color, ...rest }: { color?: string }) => rest);
    const plain = lwc.state.series.length;
    const without = createCandleChart(
      document.createElement('div'),
      [{ key: 'sma', outputs: ['sma'], pane: 'overlay', levels: [] }],
      { type: 'line', volume: true },
    );
    without.setData([bar(1, 1, 1), bar(2, 1, 2), bar(5, 2, 3), bar(6, 3, 4)]);
    without.setIndicator('sma', [point(1), point(2, null), point(5), point(6)]);
    const [plainPrice, plainSma] = lwc.state.series.slice(plain).filter((x) => x.type === 'Line');
    expect(values(price?.data ?? [])).toEqual(plainPrice?.data);
    expect(values(sma?.data ?? [])).toEqual(plainSma?.data);

    chart.setType('area');
    expect(shown('Area')[0]?.data[1]).toMatchObject({
      lineColor: 'transparent',
      topColor: 'transparent',
      bottomColor: 'transparent',
    });
    chart.setType('candles');
    expect(shown('Candlestick')[0]?.data[1]).not.toHaveProperty('color');
  });
});

describe('time and pixels', () => {
  const H = 3_600_000;
  const day = Date.UTC(2026, 10, 7);
  const bar = (h: number) => ({ t: day + h * H, o: 1, h: 1, l: 1, c: 1, v: 1 });

  it('maps a time between bars, inside a gap and after the newest bar, both ways', () => {
    const chart = createCandleChart(document.createElement('div'), [], undefined, H);
    // The gap's band takes the slot at 07:00, between the bars at 06:00 and 21:00.
    chart.setData([bar(6), bar(21)], [{ from: day + 7 * H, to: day + 21 * H }]);
    expect(chart.timeToX(day + 6.5 * H)).toBe(5);
    expect(chart.timeToX(day + 14 * H)).toBe(15);
    expect(chart.timeToX(day + 23 * H)).toBe(40);
    expect(chart.timeToX(day + 3 * H)).toBe(-30);
    expect(chart.xToTime(15)).toBe(day + 14 * H);
    expect(chart.xToTime(5)).toBe(day + 6.5 * H);
    expect(chart.xToTime(40)).toBe(day + 23 * H);
  });

  it('counts a bar appended live', () => {
    const chart = createCandleChart(document.createElement('div'), [], undefined, H);
    chart.setData([bar(6), bar(7)]);
    expect(chart.timeToX(day + 8 * H)).toBe(20);
    chart.update(bar(9));
    expect(chart.timeToX(day + 8 * H)).toBe(15);
  });
});

describe('output kinds and shifts', () => {
  afterEach(() => {
    lwc.state.series = [];
    lwc.state.range = null;
  });
  const lines = () => shown('Line');

  it('draws an output of a kind it does not know as a line, broken at a gap', () => {
    const chart = createCandleChart(document.createElement('div'), [
      {
        key: 'new',
        outputs: ['x'],
        kinds: { x: 'area' as OutputKind },
        pane: 'overlay',
        levels: [],
      },
    ]);
    chart.setData(
      [bar(1, 1, 1), bar(2, 1, 1), bar(4, 1, 1)],
      [{ from: 3 * 60_000, to: 4 * 60_000 }],
    );
    chart.setIndicator(
      'new',
      [1, 2, 4].map((i) => ({ t: i * 60_000, values: { x: i } })),
    );
    expect(lines()[0]?.data).toEqual([
      { time: 60, value: 1 },
      { time: 120, value: 2, color: 'transparent' },
      { time: 240, value: 4 },
    ]);
  });

  it('draws dots as point markers without a line', () => {
    createCandleChart(document.createElement('div'), [
      { key: 'sar', outputs: ['sar'], kinds: { sar: 'dots' }, pane: 'overlay', levels: [] },
    ]);
    expect(lines()[0]?.options).toMatchObject({ lineVisible: false, pointMarkersVisible: true });
  });

  it('colours a histogram by its sign and volume by its bar, which then replaces the volume under the price', () => {
    const chart = createCandleChart(document.createElement('div'), [
      {
        key: 'macd',
        outputs: ['histogram'],
        kinds: { histogram: 'histogram' },
        pane: 'separate',
        levels: [],
      },
      {
        key: 'vol',
        outputs: ['volume'],
        kinds: { volume: 'volume' },
        pane: 'separate',
        levels: [],
      },
    ]);
    const { up, down } = chartTheme().volume;
    const [overlay, macd, vol] = shown('Histogram');
    chart.setData([bar(1, 10, 11), bar(2, 11, 9)]);
    chart.setIndicator('macd', [
      { t: 60_000, values: { histogram: 0.5 } },
      { t: 120_000, values: { histogram: -0.5 } },
    ]);
    chart.setIndicator('vol', [
      { t: 60_000, values: { volume: 10 } },
      { t: 120_000, values: { volume: 10 } },
    ]);
    expect(macd?.data.map((p) => (p as { color?: string }).color)).toEqual([up, down]);
    expect(vol?.data.map((p) => (p as { color?: string }).color)).toEqual([up, down]);
    expect(overlay?.options.visible).toBe(false);
    chart.setVolume(true);
    expect(overlay?.options.visible).toBe(false);
  });

  it('shifts an output by bars, across a gap and past the newest bar, and reads out what is drawn', () => {
    const chart = createCandleChart(
      document.createElement('div'),
      [
        {
          key: 'ichimoku',
          outputs: ['spanA', 'lagging'],
          shifts: { spanA: 2, lagging: -1 },
          pane: 'overlay',
          levels: [],
        },
      ],
      undefined,
      60_000,
    );
    const seen: (Readout | undefined)[] = [];
    chart.onReadout((r) => seen.push(r));
    // A gap between the bars at 2 and 10 minutes.
    chart.setData([bar(1, 1, 1), bar(2, 1, 1), bar(10, 1, 1)], [{ from: 180_000, to: 600_000 }]);
    chart.setIndicator(
      'ichimoku',
      [1, 2, 10].map((i) => ({ t: i * 60_000, values: { spanA: i, lagging: -i } })),
    );
    const [spanA, lagging] = lines();
    const at = (s: typeof spanA) => s?.data.map((p) => [p.time, (p as { value?: number }).value]);
    // Two bars on: 1 is drawn at 10, past the gap; 2 and 10 one and two bar lengths past it.
    expect(at(spanA)).toEqual([
      [600, 1],
      [660, 2],
      [720, 10],
    ]);
    // One bar back, and none for the first.
    expect(at(lagging)).toEqual([
      [60, -2],
      [120, -10],
    ]);
    expect(seen.at(-1)?.indicators[0]?.values).toEqual({ spanA: 1, lagging: null });

    // A forming update of the newest point moves only where it is drawn.
    chart.updateIndicator('ichimoku', { t: 600_000, values: { spanA: 11, lagging: -11 } });
    expect(at(spanA)?.at(-1)).toEqual([720, 11]);
    expect(at(lagging)?.at(-1)).toEqual([120, -11]);
  });

  it('keeps time and pixels where they were with outputs drawn past the newest bar', () => {
    const H = 3_600_000;
    const make = (indicators: Parameters<typeof createCandleChart>[1]) => {
      const chart = createCandleChart(document.createElement('div'), indicators, undefined, H);
      chart.setData([0, 1, 2].map((i) => ({ t: i * H, o: 1, h: 1, l: 1, c: 1, v: 1 })));
      return chart;
    };
    const plain = make([]);
    const ahead = make([
      { key: 'i', outputs: ['spanA'], shifts: { spanA: 25 }, pane: 'overlay', levels: [] },
    ]);
    ahead.setIndicator('i', [{ t: 2 * H, values: { spanA: 1 } }]);
    // A drawing anchored ten hours past the newest bar.
    expect(ahead.timeToX(12 * H)).toBe(plain.timeToX(12 * H));
    expect(ahead.xToTime(120)).toBe(plain.xToTime(120));
  });
});
