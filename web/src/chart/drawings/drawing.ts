// SPDX-License-Identifier: AGPL-3.0-only

/** A point in time (UTC ms) and price; never a pixel or a bar index (FR-CHART-07). */
export interface Anchor {
  t: number;
  p: number;
}

export type Tool =
  | 'trend_line'
  | 'ray'
  | 'horizontal_line'
  | 'vertical_line'
  | 'rectangle'
  | 'fib_retracement'
  | 'text'
  | 'parallel_channel'
  | 'fib_extension'
  | 'position'
  | 'price_range'
  | 'date_range';

/** The chart's ink or one of its series colours, by token, so a drawing follows the theme. */
export type Colour =
  | 'ink'
  | 'series-1'
  | 'series-2'
  | 'series-3'
  | 'series-4'
  | 'series-5'
  | 'series-6';

export interface Style {
  color: Colour;
  width: number;
  dash: boolean;
  /** A Fibonacci retracement's levels, as fractions of its height. */
  levels?: number[];
}

export interface Drawing {
  id: string;
  tool: Tool;
  anchors: Anchor[];
  style: Style;
  text?: string;
  z: number;
  locked: boolean;
  hidden: boolean;
  /** The alert threshold a horizontal line shows, which is dragged but neither styled nor deleted. */
  alert?: { id: string; side: 'b' | 'upper' };
}

/** How many anchors each tool is placed with. */
export const anchorCount: Record<Tool, number> = {
  trend_line: 2,
  ray: 2,
  horizontal_line: 1,
  vertical_line: 1,
  rectangle: 2,
  fib_retracement: 2,
  text: 1,
  parallel_channel: 3,
  fib_extension: 3,
  // Entry, target and stop.
  position: 3,
  price_range: 2,
  date_range: 2,
};

export const fibLevels = [0, 0.236, 0.382, 0.5, 0.618, 0.786, 1];
export const fibExtensionLevels = [0, 0.618, 1, 1.272, 1.618, 2, 2.618];
export const maxText = 500;

/** Converts between anchors and CSS pixels of the price pane. */
export interface Projection {
  timeToX(t: number): number | null;
  xToTime(x: number): number | null;
  priceToY(p: number): number | null;
  yToPrice(y: number): number | null;
  width(): number;
  height(): number;
}

/** What a drawing needs from where it is drawn, besides the projection. */
export interface View extends Projection {
  /** Text width in CSS pixels at the label font. */
  measure(text: string): number;
  formatPrice(p: number): string;
  /** How many bars open in [from, to), counting past the loaded ones at the timeframe's length. */
  barsBetween(from: number, to: number): number;
  /** Where an anchor at pixel row y snaps to, when snapping is on. */
  snap?(at: Anchor, y: number): Anchor;
}

export interface Point {
  x: number;
  y: number;
}

/** What a drawing draws, in pixels, clipped to the pane. */
/** Profit or loss, drawn in the up or down colour rather than the drawing's own. */
export type Tone = 'up' | 'down';

export type Shape =
  | { kind: 'line'; a: Point; b: Point }
  | { kind: 'rect'; a: Point; b: Point; tone?: Tone }
  | { kind: 'label'; at: Point; text: string; box?: boolean; tone?: Tone };

export const labelHeight = 18;
export const labelPad = 4;

// Coordinates are clipped a little past the pane so line caps and handles stay whole.
const margin = 16;

/**
 * The part of the segment inside the pane, or null if none is (Liang-Barsky). Anchors far
 * outside the loaded bars project far off the pane, which a canvas does not draw reliably.
 */
export function clip(a: Point, b: Point, w: number, h: number): [Point, Point] | null {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  let t0 = 0;
  let t1 = 1;
  for (const [p, q] of [
    [-dx, a.x + margin],
    [dx, w + margin - a.x],
    [-dy, a.y + margin],
    [dy, h + margin - a.y],
  ] as const) {
    if (p === 0) {
      if (q < 0) return null;
      continue;
    }
    const r = q / p;
    if (p < 0) t0 = Math.max(t0, r);
    else t1 = Math.min(t1, r);
    if (t0 > t1) return null;
  }
  return [
    { x: a.x + t0 * dx, y: a.y + t0 * dy },
    { x: a.x + t1 * dx, y: a.y + t1 * dy },
  ];
}

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));

function line(a: Point, b: Point, w: number, h: number): Shape[] {
  const c = clip(a, b, w, h);
  return c ? [{ kind: 'line', a: c[0], b: c[1] }] : [];
}

/** A rectangle between two corners, clamped to a little past the pane. */
function rect(a: Point, b: Point, w: number, h: number, tone?: Tone): Shape {
  return {
    kind: 'rect',
    a: {
      x: clamp(Math.min(a.x, b.x), -margin, w + margin),
      y: clamp(Math.min(a.y, b.y), -margin, h + margin),
    },
    b: {
      x: clamp(Math.max(a.x, b.x), -margin, w + margin),
      y: clamp(Math.max(a.y, b.y), -margin, h + margin),
    },
    ...(tone && { tone }),
  };
}

/** A signed number, with a minus sign rather than a hyphen. */
const signed = (s: string, v: number) =>
  v > 0 ? `+${s}` : v < 0 ? `\u2212${s.replace('-', '')}` : s;
const percent = (from: number, to: number) => {
  const v = from === 0 ? 0 : ((to - from) / Math.abs(from)) * 100;
  return signed(`${v.toFixed(2)}%`, v);
};
const change = (view: View, from: number, to: number) =>
  `${signed(view.formatPrice(Math.abs(to - from)), to - from)} (${percent(from, to)})`;

/** A span of time as days, hours and minutes, the largest two units that are not zero. */
export function span(ms: number): string {
  const m = Math.round(Math.abs(ms) / 60_000);
  const parts: [number, string][] = [
    [Math.floor(m / 1440), 'd'],
    [Math.floor((m % 1440) / 60), 'h'],
    [m % 60, 'm'],
  ];
  const first = parts.findIndex(([n]) => n > 0);
  if (first < 0) return '0m';
  return parts
    .slice(first, first + 2)
    .filter(([n]) => n > 0)
    .map(([n, u]) => `${n}${u}`)
    .join(' ');
}

/**
 * Horizontal lines at the levels' prices from x0 to x1, labelled with the level and its
 * price. Levels closer than a label's height keep only the upper label, so none overlap.
 */
function levelLines(
  view: View,
  levels: readonly number[],
  priceOf: (level: number) => number,
  x0: number,
  x1: number,
): Shape[] {
  const w = view.width();
  const h = view.height();
  const out: Shape[] = [];
  const labels: (Shape & { kind: 'label' })[] = [];
  const left = Math.min(x0, x1);
  for (const level of levels) {
    const p = priceOf(level);
    const y = view.priceToY(p);
    if (y === null) continue;
    const seg = line({ x: left, y }, { x: Math.max(x0, x1), y }, w, h);
    out.push(...seg);
    if (seg.length > 0)
      labels.push({
        kind: 'label',
        at: { x: clamp(left, 0, w), y: y - labelHeight },
        text: `${level} (${view.formatPrice(p)})`,
      });
  }
  let free = Number.NEGATIVE_INFINITY;
  for (const l of labels.sort((x, y) => x.at.y - y.at.y)) {
    if (l.at.y < free) continue;
    out.push(l);
    free = l.at.y + labelHeight;
  }
  return out;
}

/**
 * A position's anchors from the two placed: the stop mirrors the target about the entry,
 * for a risk/reward of 1, and shares the target's time.
 */
export function placed(tool: Tool, anchors: readonly Anchor[]): Anchor[] {
  const [entry, target] = anchors;
  if (tool !== 'position' || anchors.length !== 2 || !entry || !target) return [...anchors];
  return [entry, target, { t: target.t, p: 2 * entry.p - target.p }];
}

function project(view: Projection, a: Anchor): Point | null {
  const x = view.timeToX(a.t);
  const y = view.priceToY(a.p);
  return x === null || y === null ? null : { x, y };
}

/** Where each anchor is, or null for the ones that cannot be placed. */
export function anchorPoints(view: Projection, d: Pick<Drawing, 'anchors'>): (Point | null)[] {
  return d.anchors.map((a) => project(view, a));
}

/** The shapes a drawing draws. */
export function shapes(
  view: View,
  d: Pick<Drawing, 'tool' | 'anchors' | 'style' | 'text'>,
): Shape[] {
  const w = view.width();
  const h = view.height();
  const [a, b] = anchorPoints(view, d);
  switch (d.tool) {
    case 'horizontal_line': {
      const y = d.anchors[0] && view.priceToY(d.anchors[0].p);
      return y == null ? [] : line({ x: 0, y }, { x: w, y }, w, h);
    }
    case 'vertical_line': {
      const x = d.anchors[0] && view.timeToX(d.anchors[0].t);
      return x == null ? [] : line({ x, y: 0 }, { x, y: h }, w, h);
    }
    case 'text': {
      if (!a) return [];
      const text = d.text ?? '';
      const box = { x: a.x, y: a.y - labelHeight / 2 };
      if (box.x > w + margin || box.x + view.measure(text) + 2 * labelPad < -margin) return [];
      return [{ kind: 'label', at: box, text, box: true }];
    }
  }
  if (!a || !b) return [];
  const c = anchorPoints(view, d)[2];
  switch (d.tool) {
    case 'trend_line':
      return line(a, b, w, h);
    case 'ray': {
      const len = Math.hypot(b.x - a.x, b.y - a.y);
      if (len === 0) return [];
      // Far enough to leave any pane.
      const k = (w + h + 2 * margin + Math.abs(a.x) + Math.abs(a.y)) / len;
      return line(a, { x: a.x + (b.x - a.x) * k, y: a.y + (b.y - a.y) * k }, w, h);
    }
    case 'rectangle':
      return [rect(a, b, w, h)];
    case 'fib_retracement': {
      const [from, to] = d.anchors as [Anchor, Anchor];
      // Level 0 is at the second anchor and 1 at the first, as measured back from the move.
      return levelLines(
        view,
        d.style.levels ?? fibLevels,
        (l) => to.p + (from.p - to.p) * l,
        a.x,
        b.x,
      );
    }
    case 'price_range': {
      const [from, to] = d.anchors as [Anchor, Anchor];
      const mid = (a.x + b.x) / 2;
      // Above the range when it rises, below when it falls.
      const y = to.p >= from.p ? Math.min(a.y, b.y) - labelHeight - 2 : Math.max(a.y, b.y) + 2;
      return [
        rect(a, b, w, h),
        ...line({ x: mid, y: a.y }, { x: mid, y: b.y }, w, h),
        { kind: 'label', at: { x: clamp(mid, 0, w), y }, text: change(view, from.p, to.p) },
      ];
    }
    case 'date_range': {
      const [first, last] = [...d.anchors].sort((x, y) => x.t - y.t) as [Anchor, Anchor];
      const mid = (a.y + b.y) / 2;
      const bars = view.barsBetween(first.t, last.t);
      const text = `${bars} ${bars === 1 ? 'bar' : 'bars'}, ${span(last.t - first.t)}, ${percent(first.p, last.p)}`;
      return [
        rect(a, b, w, h),
        ...line({ x: a.x, y: mid }, { x: b.x, y: mid }, w, h),
        {
          kind: 'label',
          at: { x: clamp(Math.min(a.x, b.x), 0, w), y: Math.max(a.y, b.y) + 2 },
          text,
        },
      ];
    }
  }
  // While the third anchor of a channel or extension is being placed, its first leg.
  if (!c) return line(a, b, w, h);
  switch (d.tool) {
    case 'parallel_channel': {
      // Parallel on screen through the third anchor, so it stays parallel in every scale mode.
      const dy = b.x === a.x ? c.y - a.y : c.y - (a.y + ((b.y - a.y) * (c.x - a.x)) / (b.x - a.x));
      const off = (k: number) => (p: Point) => ({ x: p.x, y: p.y + dy * k });
      return [0, 0.5, 1].flatMap((k) => line(off(k)(a), off(k)(b), w, h));
    }
    case 'fib_extension': {
      const [from, to, base] = d.anchors as [Anchor, Anchor, Anchor];
      // Levels run from the third anchor for as long as the move took.
      const end = view.timeToX(base.t + Math.abs(to.t - from.t));
      return [
        ...line(a, b, w, h),
        ...line(b, c, w, h),
        ...(end === null
          ? []
          : levelLines(
              view,
              d.style.levels ?? fibExtensionLevels,
              (l) => base.p + (to.p - from.p) * l,
              c.x,
              end,
            )),
      ];
    }
    case 'position': {
      const [entry, target, stop] = d.anchors as [Anchor, Anchor, Anchor];
      const long = target.p >= entry.p;
      const reward = Math.abs(target.p - entry.p);
      const risk = Math.abs(entry.p - stop.p);
      const stopAt = { x: b.x, y: c.y };
      const left = clamp(Math.min(a.x, b.x), 0, w);
      const ratio = risk === 0 ? '\u2014' : (reward / risk).toFixed(2);
      // Profit or loss at a price, in the trade's direction.
      const pnl = (p: number) => (long ? p - entry.p : entry.p - p);
      const result = (p: number) => {
        const v = pnl(p);
        const pct = entry.p === 0 ? 0 : (v / Math.abs(entry.p)) * 100;
        return `${signed(view.formatPrice(Math.abs(v)), v)} (${signed(`${Math.abs(pct).toFixed(2)}%`, pct)})`;
      };
      const tone = (p: number): Tone => (pnl(p) >= 0 ? 'up' : 'down');
      return [
        rect(a, b, w, h, 'up'),
        rect(a, stopAt, w, h, 'down'),
        ...line(a, { x: b.x, y: a.y }, w, h),
        {
          kind: 'label',
          at: {
            x: left,
            y: (long ? Math.min(a.y, b.y) : Math.max(a.y, b.y)) - (long ? labelHeight : 0),
          },
          text: `${long ? 'Long' : 'Short'} target ${view.formatPrice(target.p)}: ${result(target.p)}`,
          tone: tone(target.p),
        },
        {
          kind: 'label',
          at: { x: left, y: long ? Math.max(a.y, c.y) : Math.min(a.y, c.y) - labelHeight },
          text: `Stop ${view.formatPrice(stop.p)}: ${result(stop.p)}`,
          tone: tone(stop.p),
        },
        {
          kind: 'label',
          at: { x: left, y: a.y - labelHeight / 2 },
          text: `Entry ${view.formatPrice(entry.p)}, risk/reward ${ratio}`,
        },
      ];
    }
  }
  return [];
}

/**
 * Where a drawing's handles are: one per anchor, kept inside the pane for the lines that
 * span it, and null where an anchor is off the pane or cannot be placed.
 */
export function handles(view: Projection, d: Pick<Drawing, 'tool' | 'anchors'>): (Point | null)[] {
  const w = view.width();
  const h = view.height();
  return anchorPoints(view, d)
    .map((pt, i) => {
      if (d.tool === 'horizontal_line') {
        const y = view.priceToY((d.anchors[i] as Anchor).p);
        return y === null ? null : { x: clamp(pt?.x ?? w / 2, margin, w - margin), y };
      }
      if (d.tool === 'vertical_line') {
        const x = view.timeToX((d.anchors[i] as Anchor).t);
        return x === null ? null : { x, y: clamp(pt?.y ?? h / 2, margin, h - margin) };
      }
      // A position's stop is where its zone ends, at the target's time.
      if (d.tool === 'position' && i === 2) {
        const x = d.anchors[1] && view.timeToX(d.anchors[1].t);
        return x == null || !pt ? null : { x, y: pt.y };
      }
      return pt;
    })
    .map((pt) =>
      pt && pt.x >= -margin && pt.x <= w + margin && pt.y >= -margin && pt.y <= h + margin
        ? pt
        : null,
    );
}

export function distanceToSegment(p: Point, a: Point, b: Point): number {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const len2 = dx * dx + dy * dy;
  const k = len2 === 0 ? 0 : clamp(((p.x - a.x) * dx + (p.y - a.y) * dy) / len2, 0, 1);
  return Math.hypot(p.x - (a.x + k * dx), p.y - (a.y + k * dy));
}

export interface Hit {
  id: string;
  /** An anchor's index for a handle, or the body. */
  part: number | 'body';
}

/** Hit radii in CSS pixels; fingers need more. */
export const tolerance = { mouse: { handle: 8, body: 6 }, touch: { handle: 14, body: 12 } };

/**
 * The topmost visible drawing at p. Drawings are in z order, so the last is tested first;
 * a handle wins over a body, so a short line can still be resized.
 */
export function hitTest(
  view: View,
  drawings: readonly Drawing[],
  p: Point,
  touch = false,
): Hit | null {
  const tol = touch ? tolerance.touch : tolerance.mouse;
  for (let i = drawings.length - 1; i >= 0; i--) {
    const d = drawings[i] as Drawing;
    if (d.hidden) continue;
    const at = handles(view, d).findIndex(
      (hp) => hp && Math.hypot(p.x - hp.x, p.y - hp.y) <= tol.handle,
    );
    if (at >= 0) return { id: d.id, part: at };
    for (const s of shapes(view, d)) {
      if (s.kind === 'line' && distanceToSegment(p, s.a, s.b) <= tol.body)
        return { id: d.id, part: 'body' };
      if (
        s.kind === 'rect' &&
        p.x >= s.a.x - tol.body &&
        p.x <= s.b.x + tol.body &&
        p.y >= s.a.y - tol.body &&
        p.y <= s.b.y + tol.body
      )
        return { id: d.id, part: 'body' };
      if (s.kind === 'label' && s.box) {
        const width = view.measure(s.text) + 2 * labelPad;
        if (p.x >= s.at.x && p.x <= s.at.x + width && p.y >= s.at.y && p.y <= s.at.y + labelHeight)
          return { id: d.id, part: 'body' };
      }
    }
  }
  return null;
}
