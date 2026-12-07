// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, describe, expect, it, vi } from 'vitest';
import { chartTheme, createCandleChart } from './candle-chart';

// Lightweight Charts draws on a canvas, which jsdom lacks; this records what the engine asks of it.
const lwc = vi.hoisted(() => {
  type Series = {
    type: string;
    options: Record<string, unknown>;
    pane: number;
    data: { time: number }[];
  };
  const state = { series: [] as Series[] };
  const fakeSeries = (type: string, options: Record<string, unknown>, pane = 0) => {
    const s: Series = { type, options: { ...options }, pane, data: [] };
    state.series.push(s);
    return {
      setData: (data: { time: number }[]) => {
        s.data = [...data];
      },
      update: (point: { time: number }) => {
        const i = s.data.findIndex((p) => p.time === point.time);
        if (i < 0) s.data.push(point);
        else s.data[i] = point;
      },
      applyOptions: (o: Record<string, unknown>) => Object.assign(s.options, o),
      priceScale: () => ({ applyOptions() {} }),
      createPriceLine: (o: Record<string, unknown>) => ({ options: o, applyOptions() {} }),
    };
  };
  const createChart = () => ({
    addSeries: (def: string, options: Record<string, unknown>, pane?: number) =>
      fakeSeries(def, options, pane),
    panes: () => [{ setStretchFactor() {} }],
    timeScale: () => ({
      getVisibleLogicalRange: () => null,
      setVisibleLogicalRange() {},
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
  LineSeries: 'Line',
  ColorType: { Solid: 'solid' },
}));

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

    const [price, sma, rsi] = lwc.state.series.map((s) => s.options.priceFormat);
    expect(price).toEqual({ type: 'price', precision: 1, minMove: 0.5 });
    expect(sma).toEqual(price);
    expect(rsi).toBeUndefined();
  });
});
