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

/** The index of the item opening at t, or -1. */
export function indexOfTime(items: readonly Timed[], t: number): number {
  const i = indexAtOrAfter(items, t);
  return items[i]?.t === t ? i : -1;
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
