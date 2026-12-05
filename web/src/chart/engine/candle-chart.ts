// SPDX-License-Identifier: AGPL-3.0-only

import {
  CandlestickSeries,
  createChart,
  type ISeriesApi,
  LineSeries,
  type UTCTimestamp,
} from 'lightweight-charts';

export interface Bar {
  t: number; // open time, Unix ms UTC
  o: number;
  h: number;
  l: number;
  c: number;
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
  /** Replaces every bar. */
  setData(bars: Bar[]): void;
  /** Updates the last bar or appends a newer one; historical updates an older bar. */
  update(bar: Bar, historical?: boolean): void;
  /** Replaces every value of an indicator. */
  setIndicator(key: string, points: IndicatorPoint[]): void;
  /** Updates an indicator's last value or appends a newer one; historical updates an older one. */
  updateIndicator(key: string, point: IndicatorPoint, historical?: boolean): void;
  destroy(): void;
}

const palette = ['#2962ff', '#f57c00', '#9c27b0', '#00897b', '#d81b60'];

const time = (t: number) => (t / 1000) as UTCTimestamp;

const toLW = (b: Bar) => ({ time: time(b.t), open: b.o, high: b.h, low: b.l, close: b.c });

// A null value is a whitespace point, so the line has a gap instead of a fall to 0.
const toLine = (p: IndicatorPoint, output: string) => {
  const value = p.values[output];
  return value == null ? { time: time(p.t) } : { time: time(p.t), value };
};

export function createCandleChart(el: HTMLElement, indicators: IndicatorLines[] = []): CandleChart {
  const chart = createChart(el, { autoSize: true, timeScale: { timeVisible: true } });
  const series = chart.addSeries(CandlestickSeries);
  const lines = new Map<string, { output: string; series: ISeriesApi<'Line'> }[]>();
  let panes = 1;
  let colors = 0;
  for (const ind of indicators) {
    const pane = ind.pane === 'separate' ? panes++ : 0;
    const { range } = ind;
    const outputs = ind.outputs.map((output) => {
      const line = chart.addSeries(
        LineSeries,
        {
          color: palette[colors++ % palette.length] ?? 'black',
          lineWidth: 2,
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
      outputs[0]?.series.createPriceLine({
        price,
        color: '#787b86',
        lineStyle: 2,
        axisLabelVisible: true,
      });
    }
    lines.set(ind.key, outputs);
  }
  // The candles keep most of the height.
  chart.panes()[0]?.setStretchFactor(3);
  return {
    setData: (bars) => series.setData(bars.map(toLW)),
    update: (b, historical) => series.update(toLW(b), historical),
    setIndicator: (key, points) => {
      for (const { output, series } of lines.get(key) ?? []) {
        series.setData(points.map((p) => toLine(p, output)));
      }
    },
    updateIndicator: (key, point, historical) => {
      for (const { output, series } of lines.get(key) ?? [])
        series.update(toLine(point, output), historical);
    },
    destroy: () => chart.remove(),
  };
}
