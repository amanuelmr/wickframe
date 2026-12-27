// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, test } from 'vitest';
import { snap } from './snap';

const H = 3_600_000;
const bars = [
  { t: 0, o: 100, h: 110, l: 90, c: 105 },
  { t: H, o: 105, h: 120, l: 100, c: 115 },
  // A gap of eight hours.
  { t: 10 * H, o: 115, h: 118, l: 112, c: 113 },
];
// 1 px a price unit, 1000 at the top.
const priceToY = (p: number) => 1000 - p;
const at = (t: number, p: number) => snap({ t, p }, priceToY(p), bars, H, priceToY);

describe('snap', () => {
  test('moves the time to the nearest bar open', () => {
    expect(at(0.4 * H, 50).t).toBe(0);
    expect(at(0.6 * H, 50).t).toBe(H);
    expect(at(10.2 * H, 50).t).toBe(10 * H);
  });

  test('moves the price to the nearest of open, high, low and close within the radius', () => {
    expect(at(H, 119)).toEqual({ t: H, p: 120 });
    expect(at(H, 103)).toEqual({ t: H, p: 105 });
    expect(at(H, 101)).toEqual({ t: H, p: 100 });
  });

  test('keeps a price farther than the radius from every one', () => {
    expect(at(H, 140)).toEqual({ t: H, p: 140 });
    expect(at(0, 70)).toEqual({ t: 0, p: 70 });
  });

  test('leaves an anchor in a gap or past the last bar where it is', () => {
    expect(at(5 * H, 115)).toEqual({ t: 5 * H, p: 115 });
    expect(at(12 * H, 113)).toEqual({ t: 12 * H, p: 113 });
    expect(snap({ t: 0, p: 1 }, 999, [], H, priceToY)).toEqual({ t: 0, p: 1 });
  });

  test('measures the radius in pixels, so it holds at any price scale', () => {
    const tenPx = (p: number) => 1000 - p * 10;
    expect(snap({ t: H, p: 118.5 }, tenPx(118.5), bars, H, tenPx)).toEqual({ t: H, p: 118.5 });
    expect(snap({ t: H, p: 119.5 }, tenPx(119.5), bars, H, tenPx)).toEqual({ t: H, p: 120 });
  });
});
