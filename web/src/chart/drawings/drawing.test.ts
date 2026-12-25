// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, test } from 'vitest';
import { barsBetween } from '../model/bars';
import {
  type Anchor,
  type Drawing,
  fibExtensionLevels,
  handles,
  hitTest,
  placed,
  type Shape,
  shapes,
  span,
  type Tool,
  type View,
} from './drawing';

const H = 3_600_000;
const times = Array.from({ length: 40 }, (_, i) => i * H);

/** 10 px an hour from t = 0, prices on a linear or logarithmic scale, a 400 by 300 pane. */
function view(scale: 'linear' | 'log' = 'linear'): View {
  const priceToY =
    scale === 'linear' ? (p: number) => 300 - p : (p: number) => 300 - 100 * Math.log10(p);
  const yToPrice =
    scale === 'linear' ? (y: number) => 300 - y : (y: number) => 10 ** ((300 - y) / 100);
  return {
    timeToX: (t) => (t / H) * 10,
    xToTime: (x) => (x / 10) * H,
    priceToY,
    yToPrice,
    width: () => 400,
    height: () => 300,
    measure: (text) => text.length * 7,
    formatPrice: (p) => p.toFixed(2),
    barsBetween: (from, to) =>
      barsBetween(
        times.map((t) => ({ t })),
        from,
        to,
        H,
      ),
  };
}

const drawing = (tool: Tool, anchors: Anchor[], levels?: number[]): Drawing => ({
  id: tool,
  tool,
  anchors,
  style: { color: 'ink', width: 2, dash: false, ...(levels && { levels }) },
  z: 0,
  locked: false,
  hidden: false,
});

const labels = (s: Shape[]) => s.flatMap((x) => (x.kind === 'label' ? [x.text] : []));
const lines = (s: Shape[]) => s.flatMap((x) => (x.kind === 'line' ? [x] : []));
const rects = (s: Shape[]) => s.flatMap((x) => (x.kind === 'rect' ? [x] : []));

describe('a parallel channel', () => {
  test('draws its line, the parallel through the third anchor, and the middle', () => {
    const d = drawing('parallel_channel', [
      { t: 0, p: 100 },
      { t: 10 * H, p: 150 },
      { t: 5 * H, p: 75 },
    ]);
    const ys = lines(shapes(view(), d)).map((l) => [l.a.y, l.b.y]);
    // The line at t = 5h is at 125, so the parallel is 50 below it.
    expect(ys).toEqual([
      [200, 150],
      [225, 175],
      [250, 200],
    ]);
  });

  test('stays parallel on screen and through its anchors on a log scale', () => {
    const v = view('log');
    const d = drawing('parallel_channel', [
      { t: 0, p: 10 },
      { t: 10 * H, p: 100 },
      { t: 20 * H, p: 30 },
    ]);
    const [base, , far] = lines(shapes(v, d)) as [
      Shape & { kind: 'line' },
      unknown,
      Shape & { kind: 'line' },
    ];
    const slopeOf = (l: Shape & { kind: 'line' }) => (l.b.y - l.a.y) / (l.b.x - l.a.x);
    expect(slopeOf(far)).toBeCloseTo(slopeOf(base));
    // The parallel, extended to the third anchor's time, passes through it.
    const slope = (far.b.y - far.a.y) / (far.b.x - far.a.x);
    expect(far.a.y + slope * (200 - far.a.x)).toBeCloseTo(v.priceToY(30) as number);
  });

  test('is grabbed on either line and by its third handle', () => {
    const v = view();
    const d = drawing('parallel_channel', [
      { t: 0, p: 100 },
      { t: 10 * H, p: 150 },
      { t: 5 * H, p: 75 },
    ]);
    expect(hitTest(v, [d], { x: 30, y: 236 })).toEqual({ id: d.id, part: 'body' });
    expect(hitTest(v, [d], { x: 50, y: 225 - 50 - 30 })).toBeNull();
    expect(hitTest(v, [d], { x: 51, y: 224 })).toEqual({ id: d.id, part: 2 });
  });
});

describe('a Fibonacci extension', () => {
  test('projects the move from the third anchor at each level, for as long as the move took', () => {
    const d = drawing(
      'fib_extension',
      [
        { t: 0, p: 100 },
        { t: 5 * H, p: 150 },
        { t: 12 * H, p: 120 },
      ],
      [0, 1, 1.618],
    );
    const s = shapes(view(), d);
    expect(labels(s)).toEqual(['1.618 (200.90)', '1 (170.00)', '0 (120.00)']);
    const levels = lines(s).slice(2);
    expect(levels.map((l) => [l.a.x, l.b.x, l.a.y])).toEqual([
      [120, 170, 180],
      [120, 170, 130],
      [120, 170, 300 - 200.9],
    ]);
    // Its two legs.
    expect(
      lines(s)
        .slice(0, 2)
        .map((l) => [l.a, l.b]),
    ).toEqual([
      [
        { x: 0, y: 200 },
        { x: 50, y: 150 },
      ],
      [
        { x: 50, y: 150 },
        { x: 120, y: 180 },
      ],
    ]);
  });

  test('draws its first leg while the third anchor is placed', () => {
    const d = drawing('fib_extension', [
      { t: 0, p: 100 },
      { t: 5 * H, p: 150 },
    ]);
    expect(lines(shapes(view(), d))).toHaveLength(1);
    expect(fibExtensionLevels).toContain(1.618);
  });
});

describe('a position', () => {
  const long = drawing('position', [
    { t: 0, p: 100 },
    { t: 10 * H, p: 110 },
    { t: 10 * H, p: 96 },
  ]);

  test('is placed with an entry and a target, the stop mirroring the target', () => {
    expect(
      placed('position', [
        { t: 0, p: 100 },
        { t: 10 * H, p: 110 },
      ]),
    ).toEqual(long.anchors.slice(0, 2).concat({ t: 10 * H, p: 90 }));
    expect(placed('trend_line', long.anchors.slice(0, 2))).toEqual(long.anchors.slice(0, 2));
  });

  test('shows the profit and loss zones and the risk/reward', () => {
    const s = shapes(view(), long);
    expect(rects(s).map((r) => [r.tone, r.a.y, r.b.y])).toEqual([
      ['up', 190, 200],
      ['down', 200, 204],
    ]);
    expect(labels(s)).toEqual([
      'Long target 110.00: +10.00 (+10.00%)',
      'Stop 96.00: \u22124.00 (\u22124.00%)',
      'Entry 100.00, risk/reward 2.50',
    ]);
  });

  test('is short when the target is below the entry, and its profit is still positive', () => {
    const short = drawing('position', [
      { t: 0, p: 100 },
      { t: 10 * H, p: 80 },
      { t: 10 * H, p: 110 },
    ]);
    const s = shapes(view(), short);
    expect(labels(s)).toEqual([
      'Short target 80.00: +20.00 (+20.00%)',
      'Stop 110.00: \u221210.00 (\u221210.00%)',
      'Entry 100.00, risk/reward 2.00',
    ]);
    expect(s.flatMap((x) => (x.kind === 'label' && x.tone ? [x.tone] : []))).toEqual([
      'up',
      'down',
    ]);
  });

  test('has no risk/reward with its stop at the entry', () => {
    const flat = drawing('position', [
      long.anchors[0] as Anchor,
      long.anchors[1] as Anchor,
      { t: 0, p: 100 },
    ]);
    expect(labels(shapes(view(), flat))[2]).toBe('Entry 100.00, risk/reward \u2014');
  });

  test('keeps its stop handle at the target’s time, wherever the stop was dragged', () => {
    const moved = {
      ...long,
      anchors: [long.anchors[0], long.anchors[1], { t: 3 * H, p: 96 }] as Anchor[],
    };
    expect(handles(view(), moved)).toEqual([
      { x: 0, y: 200 },
      { x: 100, y: 190 },
      { x: 100, y: 204 },
    ]);
    expect(hitTest(view(), [moved], { x: 101, y: 205 })).toEqual({ id: long.id, part: 2 });
  });
});

describe('a price range', () => {
  test('measures the change in price and percent, labelled where the move went', () => {
    const up = shapes(
      view(),
      drawing('price_range', [
        { t: 0, p: 100 },
        { t: 10 * H, p: 125 },
      ]),
    );
    expect(labels(up)).toEqual(['+25.00 (+25.00%)']);
    expect(up.find((x) => x.kind === 'label')?.at.y).toBe(175 - 18 - 2);
    const down = shapes(
      view(),
      drawing('price_range', [
        { t: 0, p: 125 },
        { t: 10 * H, p: 100 },
      ]),
    );
    expect(labels(down)).toEqual(['\u221225.00 (\u221220.00%)']);
    expect(down.find((x) => x.kind === 'label')?.at.y).toBe(202);
  });
});

describe('a date range', () => {
  test('counts the bars and the time between its anchors, and the change from the earlier', () => {
    const d = drawing('date_range', [
      { t: 30 * H, p: 110 },
      { t: 4 * H, p: 100 },
    ]);
    expect(labels(shapes(view(), d))).toEqual(['26 bars, 1d 2h, +10.00%']);
  });

  test('counts bars past the loaded ones too', () => {
    const d = drawing('date_range', [
      { t: 38 * H, p: 100 },
      { t: 41 * H, p: 100 },
    ]);
    expect(labels(shapes(view(), d))).toEqual(['3 bars, 3h, 0.00%']);
  });

  test('is grabbed inside', () => {
    const d = drawing('date_range', [
      { t: 0, p: 100 },
      { t: 10 * H, p: 200 },
    ]);
    expect(hitTest(view(), [d], { x: 50, y: 150 })).toEqual({ id: d.id, part: 'body' });
  });
});

test('a span names its two largest units', () => {
  expect(span(0)).toBe('0m');
  expect(span(45 * 60_000)).toBe('45m');
  expect(span(150 * 60_000)).toBe('2h 30m');
  expect(span(26 * H)).toBe('1d 2h');
  expect(span(3 * 24 * H + 5 * 60_000)).toBe('3d');
  expect(span(-2 * H)).toBe('2h');
});
