// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from 'vitest';
import type { CandleChart, Overlay } from '../../chart/engine/candle-chart';
import { attachSessionBreaks } from './sessions';

const t = (iso: string) => Date.parse(iso);

// Bars of a stock with extended hours: 19:58 and 19:59 New York are past midnight UTC.
const bars = [
  '2026-12-23T00:58:00Z',
  '2026-12-23T00:59:00Z',
  '2026-12-23T09:00:00Z',
  '2026-12-23T09:01:00Z',
].map((iso) => ({ t: t(iso), o: 1, h: 1, l: 1, c: 1, v: 1 }));

function drawn(zone: string | undefined): number[] {
  let overlay: Overlay | undefined;
  const chart = {
    bars: () => bars,
    timeToX: (time: number) => bars.findIndex((b) => b.t === time) * 10,
    paneSize: () => ({ width: 100, height: 50 }),
    palette: () => ({ ink: '#000' }),
    addOverlay: (o: Overlay) => {
      overlay = o;
      return () => {};
    },
  } as unknown as CandleChart;
  attachSessionBreaks(chart, () => zone);
  const xs: number[] = [];
  const ctx = {
    save() {},
    restore() {},
    setLineDash() {},
    beginPath() {},
    stroke() {},
    lineTo() {},
    moveTo: (x: number) => xs.push(x),
  } as unknown as CanvasRenderingContext2D;
  overlay?.draw(ctx);
  return xs;
}

test('a break is drawn between the trading days of the market, in its time zone', () => {
  expect(drawn('America/New_York')).toEqual([15.5]);
  expect(drawn('UTC')).toEqual([]);
  expect(drawn(undefined)).toEqual([]);
});
