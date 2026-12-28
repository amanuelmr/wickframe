// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, test } from 'vitest';
import { barsBetween, logicalToTime, timeToLogical } from '../model/bars';
import { type Drawing, hitTest, shapes, type View } from './drawing';
import { type Change, DrawingLayer } from './layer';

const H = 3_600_000;
// Hourly bars 0-9, a gap, then 30-39: bars are spaced by index, so the gap takes no room.
const slots = [
  ...Array.from({ length: 10 }, (_, i) => i * H),
  ...Array.from({ length: 10 }, (_, i) => (30 + i) * H),
];
const barPx = 10;

/** 10 px a bar, 1 px a price unit with 1000 at the top, a 400 by 300 pane. */
function view(): View {
  return {
    timeToX: (t) => (timeToLogical(slots, t, H) ?? 0) * barPx,
    xToTime: (x) => logicalToTime(slots, x / barPx, H),
    priceToY: (p) => 1000 - p,
    yToPrice: (y) => 1000 - y,
    width: () => 400,
    height: () => 300,
    measure: (text) => text.length * 7,
    formatPrice: (p) => p.toFixed(2),
    barsBetween: (from, to) =>
      barsBetween(
        slots.map((t) => ({ t })),
        from,
        to,
        H,
      ),
  };
}

const x = (t: number) => (timeToLogical(slots, t, H) as number) * barPx;
const y = (p: number) => 1000 - p;

function layer() {
  const changes: Change[] = [];
  let n = 0;
  const l = new DrawingLayer(
    view(),
    (c) => changes.push(c),
    () => {},
    () => `d${++n}`,
  );
  return { l, changes };
}

function line(l: DrawingLayer, from: [number, number], to: [number, number]): Drawing {
  l.startPlacing('trend_line');
  l.pointerDown(x(from[0]), y(from[1]));
  l.pointerMove(x(to[0]), y(to[1]));
  l.pointerDown(x(to[0]), y(to[1]));
  return l.selection() as Drawing;
}

const steps = { barMs: H, tick: 0.5 };

describe('placing', () => {
  test('a trend line takes two clicks, anchored in time and price', () => {
    const { l, changes } = layer();
    l.startPlacing('trend_line');
    expect(l.pointerDown(x(2 * H), y(900))).toBe(true);
    expect(changes).toEqual([]);
    expect(l.pointerMove(x(4 * H), y(950))).toBe(true);
    expect(l.placing?.next).toEqual({ t: 4 * H, p: 950 });
    l.pointerDown(x(4 * H), y(950));
    expect(changes).toEqual([
      {
        kind: 'put',
        drawing: {
          id: 'd1',
          tool: 'trend_line',
          anchors: [
            { t: 2 * H, p: 900 },
            { t: 4 * H, p: 950 },
          ],
          style: { color: 'ink', width: 2, dash: false },
          z: 0,
          locked: false,
          hidden: false,
        },
      },
    ]);
    expect(l.selected).toBe('d1');
    expect(l.placing).toBeNull();
  });

  test('anchors times in whole ms, as they are stored', () => {
    const { l } = layer();
    l.startPlacing('horizontal_line');
    l.pointerDown(x(3 * H) + 1 / 3, y(800));
    expect(l.selection()?.anchors[0]?.t).toBe(3 * H + 120_000);
  });

  test.each(['horizontal_line', 'vertical_line', 'text'] as const)(
    'a %s takes one click',
    (tool) => {
      const { l, changes } = layer();
      l.startPlacing(tool);
      l.pointerDown(x(3 * H), y(800));
      expect(changes).toHaveLength(1);
      expect(l.selection()?.anchors).toEqual([{ t: 3 * H, p: 800 }]);
      expect(l.selection()?.text).toBe(tool === 'text' ? 'Text' : undefined);
    },
  );

  test('a retracement stores the default levels, and new drawings stack on top', () => {
    const { l } = layer();
    line(l, [1 * H, 800], [3 * H, 900]);
    l.startPlacing('fib_retracement');
    l.pointerDown(x(4 * H), y(800));
    l.pointerDown(x(6 * H), y(900));
    expect(l.selection()?.style.levels).toEqual([0, 0.236, 0.382, 0.5, 0.618, 0.786, 1]);
    expect(l.selection()?.z).toBe(1);
  });

  test('a channel and an extension take three clicks, and an extension stores its levels', () => {
    const { l, changes } = layer();
    for (const tool of ['parallel_channel', 'fib_extension'] as const) {
      l.startPlacing(tool);
      l.pointerDown(x(1 * H), y(800));
      l.pointerDown(x(3 * H), y(900));
      expect(l.placing?.anchors).toHaveLength(2);
      l.pointerDown(x(5 * H), y(850));
      expect(l.selection()?.anchors).toEqual([
        { t: 1 * H, p: 800 },
        { t: 3 * H, p: 900 },
        { t: 5 * H, p: 850 },
      ]);
    }
    expect(l.selection()?.style.levels).toEqual([0, 0.618, 1, 1.272, 1.618, 2, 2.618]);
    expect(changes).toHaveLength(2);
  });

  test('a position takes an entry and a target, and its stop mirrors the target', () => {
    const { l, changes } = layer();
    l.startPlacing('position');
    l.pointerDown(x(1 * H), y(800));
    l.pointerDown(x(4 * H), y(830));
    expect(l.placing).toBeNull();
    expect(changes[0]).toMatchObject({
      kind: 'put',
      drawing: {
        tool: 'position',
        anchors: [
          { t: 1 * H, p: 800 },
          { t: 4 * H, p: 830 },
          { t: 4 * H, p: 770 },
        ],
      },
    });
    expect(l.selection()?.style.levels).toBeUndefined();
  });

  test('Escape cancels a drawing in progress', () => {
    const { l, changes } = layer();
    l.startPlacing('rectangle');
    l.pointerDown(x(2 * H), y(900));
    expect(l.keyDown('Escape', false, steps)).toBe(true);
    expect(l.placing).toBeNull();
    l.pointerDown(x(4 * H), y(950));
    expect(changes).toEqual([]);
  });
});

describe('editing', () => {
  test('dragging the body across a gap keeps the drawing’s time span', () => {
    const { l, changes } = layer();
    line(l, [6 * H, 900], [8 * H, 950]);
    // From bar 7 to index 10, the first bar after the gap: 3 bars on screen but 23 hours.
    // Moved by pixels, the line would run from 9:00 to 31:00 across the gap.
    expect(l.pointerDown(x(7 * H), y(925))).toBe(true);
    expect(l.dragging).toBe(true);
    l.pointerMove(10 * barPx, y(935));
    l.pointerUp();
    expect(l.selection()?.anchors).toEqual([
      { t: 29 * H, p: 910 },
      { t: 31 * H, p: 960 },
    ]);
    expect(changes.at(-1)).toEqual({ kind: 'put', drawing: l.selection() });
  });

  test('dragging a handle moves only its anchor', () => {
    const { l } = layer();
    line(l, [2 * H, 900], [4 * H, 950]);
    l.pointerDown(x(4 * H), y(950));
    l.pointerMove(x(7 * H), y(970));
    l.pointerUp();
    expect(l.selection()?.anchors).toEqual([
      { t: 2 * H, p: 900 },
      { t: 7 * H, p: 970 },
    ]);
  });

  test('a click without a move saves nothing, and a click on nothing deselects', () => {
    const { l, changes } = layer();
    line(l, [2 * H, 900], [4 * H, 950]);
    l.pointerDown(x(3 * H), y(925));
    l.pointerUp();
    expect(changes).toHaveLength(1);
    expect(l.pointerDown(x(8 * H), y(700))).toBe(false);
    expect(l.selected).toBeNull();
  });

  test('Delete removes the selected drawing', () => {
    const { l, changes } = layer();
    line(l, [2 * H, 900], [4 * H, 950]);
    expect(l.keyDown('Delete', false, steps)).toBe(true);
    expect(l.drawings).toEqual([]);
    expect(changes.at(-1)).toEqual({ kind: 'delete', id: 'd1' });
  });

  test('the arrow keys nudge by a bar or a tick, and ten with Shift', () => {
    const { l } = layer();
    line(l, [2 * H, 900], [4 * H, 950]);
    l.keyDown('ArrowRight', false, steps);
    l.keyDown('ArrowUp', true, steps);
    expect(l.selection()?.anchors).toEqual([
      { t: 3 * H, p: 905 },
      { t: 5 * H, p: 955 },
    ]);
  });

  test('a locked drawing can be selected but not moved, nudged or deleted', () => {
    const { l, changes } = layer();
    const d = line(l, [2 * H, 900], [4 * H, 950]);
    l.edit(d.id, { locked: true });
    const saved = changes.length;
    l.pointerDown(x(3 * H), y(925));
    expect(l.selected).toBe(d.id);
    l.pointerMove(x(6 * H), y(925));
    l.pointerUp();
    expect(l.keyDown('Delete', false, steps)).toBe(false);
    expect(l.keyDown('ArrowLeft', false, steps)).toBe(false);
    expect(l.selection()?.anchors).toEqual(d.anchors);
    expect(changes).toHaveLength(saved);
  });

  test('a hidden drawing is not hit until shown again', () => {
    const { l } = layer();
    const d = line(l, [2 * H, 900], [4 * H, 950]);
    l.edit(d.id, { hidden: true });
    expect(l.selected).toBeNull();
    expect(l.hover(x(3 * H), y(925))).toBeNull();
    l.showAll();
    expect(l.hover(x(3 * H), y(925))).toEqual({ id: d.id, part: 'body' });
  });
});

describe('hit-testing', () => {
  const d = (over: Partial<Drawing>): Drawing => ({
    id: 'a',
    tool: 'trend_line',
    anchors: [
      { t: 2 * H, p: 900 },
      { t: 4 * H, p: 900 },
    ],
    style: { color: 'ink', width: 2, dash: false },
    z: 0,
    locked: false,
    hidden: false,
    ...over,
  });

  test('a handle wins over the body, and the topmost drawing wins', () => {
    const lower = d({ id: 'lower' });
    const upper = d({
      id: 'upper',
      z: 1,
      anchors: [
        { t: 3 * H, p: 850 },
        { t: 3 * H, p: 950 },
      ],
    });
    expect(hitTest(view(), [lower, upper], { x: x(2 * H) + 3, y: y(900) })).toEqual({
      id: 'lower',
      part: 0,
    });
    expect(hitTest(view(), [lower, upper], { x: x(3 * H), y: y(900) })).toEqual({
      id: 'upper',
      part: 'body',
    });
  });

  test('a finger reaches further than a mouse', () => {
    const at = { x: x(3 * H), y: y(900) + 10 };
    expect(hitTest(view(), [d({})], at)).toBeNull();
    expect(hitTest(view(), [d({})], at, true)).toEqual({ id: 'a', part: 'body' });
  });

  test('a rectangle is grabbed inside, and a text label by its box', () => {
    const rect = d({
      tool: 'rectangle',
      anchors: [
        { t: 2 * H, p: 900 },
        { t: 6 * H, p: 800 },
      ],
    });
    expect(hitTest(view(), [rect], { x: x(4 * H), y: y(850) })).toEqual({ id: 'a', part: 'body' });
    const label = d({ tool: 'text', anchors: [{ t: 2 * H, p: 900 }], text: 'Breakout' });
    expect(hitTest(view(), [label], { x: x(2 * H) + 40, y: y(900) })).toEqual({
      id: 'a',
      part: 'body',
    });
    expect(hitTest(view(), [label], { x: x(2 * H) + 80, y: y(900) })).toBeNull();
  });
});

describe('anchors outside the loaded bars', () => {
  const finite = (n: number) => Number.isFinite(n) && Math.abs(n) < 1e4;
  const draw = (tool: Drawing['tool'], ...anchors: { t: number; p: number }[]) =>
    shapes(view(), { tool, anchors, style: { color: 'ink', width: 1, dash: false } });

  test('a horizontal line far in the past still spans the pane', () => {
    expect(draw('horizontal_line', { t: -1e6 * H, p: 900 })).toEqual([
      { kind: 'line', a: { x: 0, y: 100 }, b: { x: 400, y: 100 } },
    ]);
  });

  test('a vertical line or trend line wholly off the pane draws nothing', () => {
    expect(draw('vertical_line', { t: -1e6 * H, p: 900 })).toEqual([]);
    expect(draw('trend_line', { t: -1e6 * H, p: 900 }, { t: -1e5 * H, p: 950 })).toEqual([]);
  });

  test('a ray from before the loaded bars is clipped to the pane', () => {
    const [s] = draw('ray', { t: -1e5 * H, p: 900 }, { t: -1e5 * H + H, p: 900 });
    expect(s?.kind).toBe('line');
    if (s?.kind !== 'line') return;
    expect([s.a.x, s.a.y, s.b.x, s.b.y].every(finite)).toBe(true);
    expect(s.a.x).toBe(-16);
    expect(s.b.x).toBe(416);
  });

  test('a retracement labels each level with its price', () => {
    const labels = shapes(view(), {
      tool: 'fib_retracement',
      anchors: [
        { t: 2 * H, p: 800 },
        { t: 6 * H, p: 900 },
      ],
      style: { color: 'ink', width: 1, dash: false, levels: [0, 0.5, 1] },
    }).flatMap((s) => (s.kind === 'label' ? [s.text] : []));
    expect(labels).toEqual(['0 (900.00)', '0.5 (850.00)', '1 (800.00)']);
  });

  test('levels closer than a label keep their lines but only the upper label', () => {
    const drawn = shapes(view(), {
      tool: 'fib_retracement',
      anchors: [
        { t: 2 * H, p: 800 },
        { t: 6 * H, p: 900 },
      ],
      style: { color: 'ink', width: 1, dash: false, levels: [0.01, 0, 0.5, 1] },
    });
    expect(drawn.filter((s) => s.kind === 'line')).toHaveLength(4);
    expect(drawn.flatMap((s) => (s.kind === 'label' ? [s.text] : []))).toEqual([
      '0 (900.00)',
      '0.5 (850.00)',
      '1 (800.00)',
    ]);
  });
});

describe('snapping', () => {
  function snapping() {
    const changes: Change[] = [];
    // Snaps every anchor to 2h and price 900.
    const l = new DrawingLayer(
      { ...view(), snap: () => ({ t: 2 * H, p: 900 }) },
      (c) => changes.push(c),
      () => {},
      () => 'd1',
    );
    return { l, changes };
  }

  test('places anchors where the view snaps them', () => {
    const { l } = snapping();
    l.startPlacing('trend_line');
    l.pointerDown(x(3 * H), y(925));
    expect(l.placing?.anchors).toEqual([{ t: 2 * H, p: 900 }]);
  });

  test('the modifier holds it off', () => {
    const { l } = snapping();
    l.startPlacing('trend_line');
    l.pointerDown(x(3 * H), y(925), false, true);
    l.pointerMove(x(4 * H), y(950), true);
    expect(l.placing?.anchors).toEqual([{ t: 3 * H, p: 925 }]);
    expect(l.placing?.next).toEqual({ t: 4 * H, p: 950 });
  });
});

describe('undo and redo', () => {
  const z = (l: DrawingLayer, shift = false) => l.keyDown('z', shift, steps, true);

  test('undo a create deletes the drawing and redo puts it back, both saved', () => {
    const { l, changes } = layer();
    const d = line(l, [2 * H, 900], [4 * H, 950]);
    expect(z(l)).toBe(true);
    expect(l.drawings).toEqual([]);
    expect(changes.at(-1)).toEqual({ kind: 'delete', id: 'd1' });
    expect(z(l, true)).toBe(true);
    expect(l.drawings).toEqual([d]);
    expect(changes.at(-1)).toEqual({ kind: 'put', drawing: d });
  });

  test('undo a move, an edit and a delete puts back the drawing as it was', () => {
    const { l, changes } = layer();
    const d = line(l, [2 * H, 900], [4 * H, 950]);
    l.pointerDown(x(3 * H), y(925));
    l.pointerMove(x(5 * H), y(925));
    l.pointerUp();
    const moved = l.selection() as Drawing;
    l.edit('d1', { text: 'note' });
    l.remove('d1');

    z(l);
    expect(l.drawings).toEqual([{ ...moved, text: 'note' }]);
    z(l);
    expect(l.drawings).toEqual([moved]);
    z(l);
    expect(l.drawings).toEqual([d]);
    expect(changes.at(-1)).toEqual({ kind: 'put', drawing: d });
    z(l, true);
    expect(l.drawings).toEqual([moved]);
  });

  test('a new change clears what redo would put back', () => {
    const { l } = layer();
    line(l, [2 * H, 900], [4 * H, 950]);
    l.edit('d1', { text: 'a' });
    z(l);
    l.edit('d1', { text: 'b' });
    expect(z(l, true)).toBe(false);
    expect(l.selection()?.text).toBe('b');
  });

  test('keeps the last 100 changes', () => {
    const { l } = layer();
    line(l, [2 * H, 900], [4 * H, 950]);
    for (let i = 0; i < 150; i++) l.edit('d1', { text: String(i) });
    let undone = 0;
    while (z(l)) undone++;
    expect(undone).toBe(100);
    expect(l.selection()?.text).toBe('49');
  });

  test('Z without the modifier, or during a drag, does nothing', () => {
    const { l } = layer();
    line(l, [2 * H, 900], [4 * H, 950]);
    expect(l.keyDown('z', false, steps)).toBe(false);
    l.pointerDown(x(3 * H), y(925));
    expect(z(l)).toBe(false);
  });

  test('an alert line drags and undoes as a drawing, but Delete keeps it', () => {
    const { l, changes } = layer();
    const alertLine: Drawing = {
      id: 'alert:a1:b',
      tool: 'horizontal_line',
      anchors: [{ t: 0, p: 900 }],
      style: { color: 'series-3', width: 1, dash: true },
      z: 0,
      locked: false,
      hidden: false,
      alert: { id: 'a1', side: 'b' },
    };
    l.load([alertLine]);
    l.pointerDown(x(3 * H), y(900));
    l.pointerMove(x(3 * H), y(950));
    l.pointerUp();
    expect(changes.at(-1)).toMatchObject({ kind: 'put', drawing: { anchors: [{ p: 950 }] } });
    expect(l.keyDown('Delete', false, steps)).toBe(false);
    z(l);
    expect(changes.at(-1)).toEqual({ kind: 'put', drawing: alertLine });
  });
});
