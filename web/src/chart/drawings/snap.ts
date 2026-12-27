// SPDX-License-Identifier: AGPL-3.0-only

import type { Anchor } from './drawing';

/** A bar's open time and prices, as snapping reads them. */
export interface OHLC {
  t: number;
  o: number;
  h: number;
  l: number;
  c: number;
}

/** How near, in CSS pixels, a price must be to snap to a bar's open, high, low or close. */
export const snapRadius = 12;

/**
 * Moves an anchor to the open time of the nearest bar, and its price to that bar's open,
 * high, low or close nearest the pointer when one is within snapRadius pixels. An anchor
 * more than a bar's length from every bar (in a gap or past the last bar) is left where it
 * is. bars are sorted by time; y is the pointer's pixel row.
 */
export function snap(
  at: Anchor,
  y: number,
  bars: readonly OHLC[],
  barMs: number,
  priceToY: (p: number) => number | null,
): Anchor {
  let lo = 0;
  let hi = bars.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if ((bars[mid] as OHLC).t < at.t) lo = mid + 1;
    else hi = mid;
  }
  const near = [bars[lo - 1], bars[lo]]
    .filter((b): b is OHLC => b !== undefined)
    .sort((a, b) => Math.abs(a.t - at.t) - Math.abs(b.t - at.t))[0];
  if (!near || Math.abs(near.t - at.t) >= barMs) return at;
  let p = at.p;
  let best = snapRadius;
  for (const price of [near.o, near.h, near.l, near.c]) {
    const py = priceToY(price);
    if (py !== null && Math.abs(py - y) <= best) {
      best = Math.abs(py - y);
      p = price;
    }
  }
  return { t: near.t, p };
}
