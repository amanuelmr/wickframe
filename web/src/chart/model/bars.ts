// SPDX-License-Identifier: AGPL-3.0-only

/** Anything with an open time: a bar, or an indicator's values for one. */
export interface Timed {
  t: number;
}

/** Returns the items older than page's first, then page: a newer load replaces what it covers. */
export function replaceFrom<T extends Timed>(items: readonly T[], page: readonly T[]): T[] {
  const first = page[0];
  if (!first) return [...items];
  return [...items.slice(0, indexAtOrAfter(items, first.t)), ...page];
}

/** Returns the items of older that open before the first of items, then items. */
export function prependOlder<T extends Timed>(items: readonly T[], older: readonly T[]): T[] {
  const first = items[0];
  if (!first) return [...older];
  return [...older.slice(0, indexAtOrAfter(older, first.t)), ...items];
}

/**
 * Replaces the item opening at u's time, or appends u if it is newer than the last.
 * An older u with no item at its time is dropped.
 */
export function upsert<T extends Timed>(items: T[], u: T): void {
  const last = items.at(-1);
  if (!last || u.t > last.t) {
    items.push(u);
    return;
  }
  const i = indexAtOrAfter(items, u.t);
  if (items[i]?.t === u.t) items[i] = u;
}

/**
 * The fractional index of any time among the sorted times. Inside them it interpolates
 * between neighbours, so a time between two (a weekend, a gap) lands between them; before
 * the first and after the last it extrapolates by intervalMs.
 */
export function timeToLogical(
  times: readonly number[],
  t: number,
  intervalMs: number,
): number | null {
  const first = times[0];
  const last = times.at(-1);
  if (first === undefined || last === undefined) return null;
  if (t <= first) return (t - first) / intervalMs;
  if (t >= last) return times.length - 1 + (t - last) / intervalMs;
  let lo = 0;
  let hi = times.length - 1;
  while (hi - lo > 1) {
    const mid = (lo + hi) >> 1;
    if ((times[mid] as number) <= t) lo = mid;
    else hi = mid;
  }
  const t0 = times[lo] as number;
  return lo + (t - t0) / ((times[hi] as number) - t0);
}

/** The inverse of timeToLogical. */
export function logicalToTime(
  times: readonly number[],
  logical: number,
  intervalMs: number,
): number | null {
  const first = times[0];
  const last = times.at(-1);
  if (first === undefined || last === undefined) return null;
  const n = times.length;
  if (logical <= 0) return first + logical * intervalMs;
  if (logical >= n - 1) return last + (logical - (n - 1)) * intervalMs;
  const i = Math.floor(logical);
  const t0 = times[i] as number;
  return t0 + (logical - i) * ((times[i + 1] as number) - t0);
}

/** The index of the item opening at t, or -1. */
export function indexOfTime(items: readonly Timed[], t: number): number {
  const i = indexAtOrAfter(items, t);
  return items[i]?.t === t ? i : -1;
}

/** The index of the last item opening at or before t, or -1. */
export function indexAtOrBefore(items: readonly Timed[], t: number): number {
  const i = indexAtOrAfter(items, t);
  return items[i]?.t === t ? i : i - 1;
}

function indexAtOrAfter(items: readonly Timed[], t: number): number {
  let lo = 0;
  let hi = items.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if ((items[mid] as Timed).t < t) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

/**
 * How many bars open in [from, to): the items among them, and every barMs before the first
 * and after the last, where none are loaded.
 */
export function barsBetween(
  items: readonly Timed[],
  from: number,
  to: number,
  barMs: number,
): number {
  const first = items[0]?.t;
  const last = items.at(-1)?.t;
  if (first === undefined || last === undefined || to <= from) return 0;
  const loaded = indexAtOrAfter(items, to) - indexAtOrAfter(items, from);
  const before = Math.max(
    0,
    Math.floor((first - from) / barMs) - Math.max(0, Math.floor((first - to) / barMs)),
  );
  const after = Math.max(
    0,
    Math.ceil((to - last) / barMs) - Math.max(1, Math.ceil((from - last) / barMs)),
  );
  return loaded + before + after;
}
