// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, test } from 'vitest';
import { prependOlder, replaceFrom, upsert } from './bars';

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
