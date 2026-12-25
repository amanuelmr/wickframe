// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from 'vitest';
import { freshnessLabel, freshnessOf, sourceConfigured, statusLabel } from './labels';

test('a status is named in words, with when a source retries', () => {
  expect(statusLabel({ state: 'connected' })).toBe('Connected');
  expect(statusLabel({ state: 'connecting', retryAt: '2026-12-24T09:31:05Z' })).toBe(
    'Connecting, retrying at 09:31:05 UTC',
  );
  expect(statusLabel({ state: 'error', lastError: 'x' })).toBe('Error');
  expect(statusLabel({ state: 'error', lastError: 'x', retryAt: '2026-12-24T09:31:05Z' })).toBe(
    'Error, retrying at 09:31:05 UTC',
  );
  expect(statusLabel({ state: 'disabled' })).toBe('Disabled');
});

test('freshness is named with the delay of a delayed source', () => {
  expect(freshnessLabel('realtime')).toBe('Real-time');
  expect(freshnessLabel('eod')).toBe('End of day');
  expect(freshnessLabel('delayed(15m0s)')).toBe('Delayed 15m');
  expect(freshnessLabel('delayed(1h0m0s)')).toBe('Delayed 1h');
  expect(freshnessLabel('delayed(1h30m0s)')).toBe('Delayed 1h30m');
});

test('imported instruments need no source and are never late', () => {
  const sources = [{ slug: 'kraken', freshness: 'realtime' }];
  expect(sourceConfigured(sources, 'kraken:XBTUSD')).toBe(true);
  expect(sourceConfigured(sources, 'binance:BTCUSDT')).toBe(false);
  expect(sourceConfigured(sources, 'csv:EURUSD')).toBe(true);
  expect(freshnessOf('kraken:XBTUSD', sources[0])).toBe('realtime');
  expect(freshnessOf('csv:EURUSD')).toBe('eod');
});
