// SPDX-License-Identifier: AGPL-3.0-only

import type { SourceState } from '../../realtime/candles';

/** Why a chart may not show the market as it is now. */
export type Staleness = 'reconnecting' | 'source' | 'disabled' | 'stale';

/** What each reason is called where it is shown. */
export const staleLabels: Record<Staleness, string> = {
  reconnecting: 'Reconnecting to the server',
  source: 'Source reconnecting',
  disabled: 'Source disabled',
  stale: 'No new data',
};

const day = 86_400_000;
const tfUnits: Record<string, number> = {
  m: 60_000,
  h: 3_600_000,
  D: day,
  W: 7 * day,
  M: 31 * day,
};
const durationUnits: Record<string, number> = { ms: 1, s: 1_000, m: 60_000, h: 3_600_000 };

/**
 * How long after it opens a bar may still be the newest: two bars, as a bar can open
 * without a trade yet, plus the source's delay. Bars from a source with end-of-day
 * data are never late.
 */
export function staleAfter(tf: string, freshness = 'realtime'): number {
  if (freshness === 'eod') return Number.POSITIVE_INFINITY;
  let delay = 0;
  // A Go duration, such as delayed(15m0s).
  for (const [, v = '', u = ''] of freshness.matchAll(/(\d+(?:\.\d+)?)(ms|h|m|s)/g))
    delay += Number(v) * (durationUnits[u] ?? 0);
  return 2 * barLength(tf) + delay;
}

/** A bar's length in ms, a month taken as 31 days. */
export function barLength(tf: string): number {
  const [, n = '', unit = ''] = /^(\d+)(\w)$/.exec(tf) ?? [];
  return Number(n) * (tfUnits[unit] ?? Number.NaN);
}

/**
 * The reason to show, if any: the socket is reconnecting, the source's stream is, or the
 * newest bar opened longer ago than after.
 */
export function staleness(
  socket: 'connected' | 'reconnecting',
  source: SourceState,
  newestT: number | undefined,
  after: number,
  now: number,
): Staleness | null {
  if (socket === 'reconnecting') return 'reconnecting';
  if (source === 'disconnected') return 'source';
  if (source === 'disabled') return 'disabled';
  if (newestT !== undefined && now - newestT > after) return 'stale';
  return null;
}
