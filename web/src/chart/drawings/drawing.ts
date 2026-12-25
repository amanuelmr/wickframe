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
}

export interface Point {
  x: number;
  y: number;
}

/** What a drawing draws, in pixels, clipped to the pane. */
export type Shape =
  | { kind: 'line'; a: Point; b: Point }
  | { kind: 'rect'; a: Point; b: Point }
  | { kind: 'label'; at: Point; text: string; box?: boolean };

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
      return [
        {
          kind: 'rect',
          a: {
            x: clamp(Math.min(a.x, b.x), -margin, w + margin),
            y: clamp(Math.min(a.y, b.y), -margin, h + margin),
          },
          b: {
            x: clamp(Math.max(a.x, b.x), -margin, w + margin),
            y: clamp(Math.max(a.y, b.y), -margin, h + margin),
          },
        },
      ];
    case 'fib_retracement': {
      const [from, to] = d.anchors as [Anchor, Anchor];
      const out: Shape[] = [];
      const labels: (Shape & { kind: 'label' })[] = [];
      for (const level of d.style.levels ?? fibLevels) {
        // Level 0 is at the second anchor and 1 at the first, as measured back from the move.
        const p = to.p + (from.p - to.p) * level;
        const y = view.priceToY(p);
        if (y === null) continue;
        const left = Math.min(a.x, b.x);
        const seg = line({ x: left, y }, { x: Math.max(a.x, b.x), y }, w, h);
        out.push(...seg);
        if (seg.length > 0)
          labels.push({
            kind: 'label',
            at: { x: clamp(left, 0, w), y: y - labelHeight },
            text: `${level} (${view.formatPrice(p)})`,
          });
      }
      // Levels closer than a label's height keep only the upper label, so none overlap.
      let free = Number.NEGATIVE_INFINITY;
      for (const l of labels.sort((x, y) => x.at.y - y.at.y)) {
        if (l.at.y < free) continue;
        out.push(l);
        free = l.at.y + labelHeight;
      }
      return out;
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
