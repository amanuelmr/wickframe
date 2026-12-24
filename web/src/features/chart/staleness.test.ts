// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import { staleAfter, staleness } from './staleness';

describe('staleAfter', () => {
  it('allows two bars, plus the delay of a delayed source, and never for end-of-day data', () => {
    expect(staleAfter('1m')).toBe(120_000);
    expect(staleAfter('4h', 'realtime')).toBe(8 * 3_600_000);
    expect(staleAfter('1D', 'delayed(15m0s)')).toBe(2 * 86_400_000 + 900_000);
    expect(staleAfter('1m', 'delayed(1h30m)')).toBe(120_000 + 5_400_000);
    expect(staleAfter('1D', 'eod')).toBe(Number.POSITIVE_INFINITY);
  });
});

describe('staleness', () => {
  const t = 1_000_000_000_000;

  it('names the socket first, then the source, then a newest bar that is too old', () => {
    expect(staleness('reconnecting', 'disconnected', t, 120_000, t + 200_000)).toBe('reconnecting');
    expect(staleness('connected', 'disconnected', t, 120_000, t)).toBe('source');
    expect(staleness('connected', 'disabled', t, 120_000, t)).toBe('disabled');
    expect(staleness('connected', 'connected', t, 120_000, t + 120_001)).toBe('stale');
  });

  it('is fresh at the limit, and with no bars yet', () => {
    expect(staleness('connected', 'connected', t, 120_000, t + 120_000)).toBeNull();
    expect(staleness('connected', 'connected', undefined, 120_000, t)).toBeNull();
  });
});
