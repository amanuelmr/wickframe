// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, test } from 'vitest';
import {
  barsBetween,
  logicalToTime,
  prependOlder,
  replaceFrom,
  timeToLogical,
  upsert,
} from './bars';

const at = (...ts: number[]) => ts.map((t) => ({ t, v: 0 }));
const times = (items: { t: number }[]) => items.map((i) => i.t);

describe('replaceFrom', () => {
  test('keeps the items older than the page and replaces the rest', () => {
    const items = at(1, 2, 3, 4);
    const got = replaceFrom(items, [
      { t: 3, v: 1 },
      { t: 5, v: 1 },
    ]);
    expect(got).toEqual([...at(1, 2), { t: 3, v: 1 }, { t: 5, v: 1 }]);
  });

  test('keeps every item for an empty page', () => {
    expect(times(replaceFrom(at(1, 2), []))).toEqual([1, 2]);
  });
});

describe('prependOlder', () => {
  test('adds only the items older than the first, so none is duplicated', () => {
    const got = prependOlder(at(3, 4), [...at(1, 2), { t: 3, v: 9 }]);
    expect(got).toEqual(at(1, 2, 3, 4));
  });

  test('takes all of older when there are no items yet', () => {
    expect(times(prependOlder([], at(1, 2)))).toEqual([1, 2]);
  });
});

describe('upsert', () => {
  test('appends a newer item, replaces one at a shown time, and drops an unknown older one', () => {
    const items = at(1, 3);
    upsert(items, { t: 4, v: 0 });
    upsert(items, { t: 3, v: 7 });
    upsert(items, { t: 1, v: 5 });
    upsert(items, { t: 2, v: 0 });
    expect(items).toEqual([
      { t: 1, v: 5 },
      { t: 3, v: 7 },
      { t: 4, v: 0 },
    ]);
  });
});

const H = 3_600_000;
const M = 60_000;
// Friday 22:00 and 23:00, then Monday 00:00 and 01:00 (a weekend after index 1).
const fri = Date.UTC(2026, 0, 2, 22);
const mon = Date.UTC(2026, 0, 5, 0);
const week = [fri, fri + H, mon, mon + H];

describe('timeToLogical', () => {
  test.each([
    ['an exact bar time', mon, 2],
    ['halfway between two bars', fri + H / 2, 0.5],
    ['inside the weekend', fri + H + (mon - fri - H) / 2, 1.5],
    ['before the first bar', fri - 3 * H, -3],
    ['after the last bar, in the future', mon + 11 * H, 13],
  ])('maps %s', (_, t, want) => {
    expect(timeToLogical(week, t, H)).toBeCloseTo(want, 9);
  });

  test('returns null without bars', () => {
    expect(timeToLogical([], mon, H)).toBeNull();
    expect(logicalToTime([], 1, H)).toBeNull();
  });

  test('places a time inside a gap in proportion across the band slot at its start', () => {
    // Bars at 06:00 and 21:00 with a gap 07:00-21:00, whose band takes the slot at 07:00.
    const day = Date.UTC(2026, 10, 7);
    const slots = [day + 6 * H, day + 7 * H, day + 21 * H];
    expect(timeToLogical(slots, day + 6.5 * H, H)).toBeCloseTo(0.5, 9);
    expect(timeToLogical(slots, day + 14 * H, H)).toBeCloseTo(1.5, 9);
  });

  test('places a minute-chart time between the hours of an hourly chart, and on its bar again', () => {
    const t = mon + 37 * M;
    const minutes = Array.from({ length: 120 }, (_, i) => mon + i * M);
    expect(timeToLogical(week, t, H)).toBeCloseTo(2 + 37 / 60, 9);
    expect(timeToLogical(minutes, t, M)).toBe(37);
  });
});

test.each([-3, 0, 0.5, 1.5, 2, 3, 13])('logicalToTime inverts timeToLogical at %d', (logical) => {
  const t = logicalToTime(week, logical, H) as number;
  expect(timeToLogical(week, t, H)).toBeCloseTo(logical, 9);
});

test('bars between two times count the loaded bars, and every bar length past them', () => {
  const h = 3_600_000;
  // A weekend with no bars from 3h to 50h.
  const items = [0, 1, 2, 3, 50, 51].map((i) => ({ t: i * h }));
  expect(barsBetween(items, 0, 4 * h, h)).toBe(4);
  expect(barsBetween(items, 2 * h, 51 * h, h)).toBe(3);
  expect(barsBetween(items, 1 * h, 1 * h, h)).toBe(0);
  expect(barsBetween(items, -3 * h, 1 * h, h)).toBe(4);
  expect(barsBetween(items, -5 * h, -2 * h, h)).toBe(3);
  expect(barsBetween(items, 51 * h, 54 * h, h)).toBe(3);
  expect(barsBetween(items, 53 * h, 55 * h, h)).toBe(2);
  expect(barsBetween(items, -1 * h, 53 * h, h)).toBe(1 + 6 + 1);
  expect(barsBetween([], 0, h, h)).toBe(0);
});
