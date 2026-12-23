// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, test } from 'vitest';
import { decimalsFromTick, formatChange, formatPercent, formatPrice, formatVolume } from './format';

describe('decimalsFromTick', () => {
  test.each([
    [0.01, 2],
    [0.5, 1],
    [0.00001, 5],
    [1e-8, 8],
    [0.25, 2],
    [1, 0],
    [5, 0],
  ])('%s → %s', (tick, decimals) => {
    expect(decimalsFromTick(tick)).toBe(decimals);
  });

  test('refuses a tick size that is not positive', () => {
    expect(() => decimalsFromTick(0)).toThrow(RangeError);
    expect(() => decimalsFromTick(-0.01)).toThrow(RangeError);
  });
});

test('formats prices, changes and volume for the readout', () => {
  expect(formatPrice(47_805.2, 1)).toBe('47,805.2');
  expect(formatPrice(0.1, 5)).toBe('0.10000');
  expect(formatChange(-0.004, 2)).toBe('0.00');
  expect(formatChange(12.5, 2)).toBe('+12.50');
  expect(formatChange(-12.5, 2)).toBe('−12.50');
  expect(formatPercent(-0.0123)).toBe('−1.23%');
  expect(formatVolume(1234)).toBe('1.23K');
  expect(formatVolume(3_400_000)).toBe('3.4M');
  expect(formatVolume(12.46102831)).toBe('12.5');
});
