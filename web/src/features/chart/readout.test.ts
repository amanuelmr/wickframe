// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from 'vitest';
import { gapSpan, readoutView } from './readout';

const bar = { t: 0, o: 100, h: 104.5, l: 99, c: 103.5, v: 1234 };
const indicators = [
  { key: 'bb', label: 'BB 20 2', outputs: ['upper', 'middle', 'lower'], range: false },
  { key: 'rsi', label: 'RSI 14', outputs: ['rsi'], range: true },
];
const text = (el: HTMLElement) => [...el.children].map((row) => row.textContent);

test('shows the bar to the tick size, its change from the previous close, and each indicator in its colour', () => {
  const el = document.createElement('div');
  const show = readoutView(el, indicators);
  show(
    {
      bar,
      previousClose: 102,
      indicators: [
        { key: 'bb', color: 'rgb(1, 2, 3)', values: { upper: 105.25, middle: 102, lower: 98.75 } },
        { key: 'rsi', color: 'rgb(4, 5, 6)', values: { rsi: null } },
      ],
    },
    1,
  );
  expect(text(el)).toEqual([
    'O100.0H104.5L99.0C103.5+1.5 (+1.47%)V1.23K',
    'BB 20 2105.3102.098.8',
    'RSI 14—',
    '',
  ]);
  const change = el.querySelectorAll('span.inline-block')[4] as HTMLElement;
  expect(change.className).toContain('text-up');
  const lower = el.querySelectorAll('span.inline-block')[8] as HTMLElement;
  expect(lower.style.color).toBe('rgb(1, 2, 3)');

  show({ bar: { ...bar, c: 101.97 }, previousClose: 102, indicators: [] }, 1);
  expect(change.className).toContain('text-muted-foreground'); // -0.03 shows as 0.0
  show(
    { bar, previousClose: 103, indicators: [{ key: 'rsi', color: '', values: { rsi: 61.234 } }] },
    1,
  );
  expect(text(el)[2]).toBe('RSI 1461.23');
});

test('reads out an indicator in a pane of its own at the top of that pane', () => {
  const el = document.createElement('div');
  readoutView(el, indicators)(
    {
      bar,
      indicators: [
        { key: 'bb', color: '', values: {} },
        { key: 'rsi', color: '', values: { rsi: 50 }, top: 412 },
      ],
    },
    1,
  );
  const [, bb, rsi] = el.children as unknown as HTMLElement[];
  expect(bb?.className).not.toContain('absolute');
  expect(rsi?.className).toContain('absolute');
  expect(rsi?.style.top).toBe('412px');
});

test('shows dashes with no bar, and keeps each value as wide as its widest yet', () => {
  const el = document.createElement('div');
  const show = readoutView(el, []);
  show({ bar: { ...bar, o: 10_000 }, indicators: [] }, 2);
  const open = el.querySelector('span.inline-block') as HTMLElement;
  expect(open.style.minWidth).toBe('9ch');
  show(undefined, 2);
  expect(text(el)).toEqual(['O—H—L—C——V—', '']);
  expect(open.style.minWidth).toBe('9ch');
});

test('says what a gap is missing, naming the source', () => {
  const el = document.createElement('div');
  const show = readoutView(el, []);
  const gap = { from: Date.UTC(2026, 10, 7, 7), to: Date.UTC(2026, 10, 7, 21) };
  show({ gap, indicators: [] }, 1, 'Kraken');
  expect(text(el)).toEqual(['O—H—L—C——V—', 'No data from Kraken · 7 Nov 07:00–21:00 UTC']);
  show({ bar, indicators: [] }, 1, 'Kraken');
  expect(text(el)[1]).toBe('');
  expect(gapSpan(Date.UTC(2026, 10, 7, 22), Date.UTC(2026, 10, 8, 3))).toBe(
    '7 Nov 22:00–8 Nov 03:00 UTC',
  );
});
