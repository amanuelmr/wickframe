// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from 'vitest';
import { readoutView } from './readout';
import { legendLines, snapshotName } from './snapshot';

test('a snapshot is named after the symbol, timeframe and UTC date', () => {
  const late = Date.UTC(2026, 11, 25, 23, 59);
  expect(snapshotName('binance:BTCUSDT', '1h', late)).toBe('BTCUSDT-1h-2026-12-25.png');
  expect(snapshotName('csv:EUR/USD', '1D', late)).toBe('EUR_USD-1D-2026-12-25.png');
});

test('the legend becomes a line a row, as shown', () => {
  const el = document.createElement('div');
  const show = readoutView(el, [{ key: 'rsi', label: 'RSI 14', outputs: ['rsi'], range: true }]);
  show(
    {
      bar: { t: 0, o: 100, h: 102, l: 99, c: 101, v: 1500 },
      previousClose: 100,
      indicators: [{ key: 'rsi', color: '#000', values: { rsi: 55.5 } }],
    },
    2,
  );
  expect(legendLines(el)).toEqual([
    'O 100.00 H 102.00 L 99.00 C 101.00 +1.00 (+1.00%) V 1.5K',
    'RSI 14 55.50',
  ]);
});
