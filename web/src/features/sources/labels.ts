// SPDX-License-Identifier: AGPL-3.0-only

import type { SourceStatus } from '../../api/generated/wickframe';

/** A time as HH:MM:SS UTC. */
export const utcTime = (t: string | number) => `${new Date(t).toISOString().slice(11, 19)} UTC`;

/** How a source is doing, in words, so nothing depends on colour. */
export function statusLabel(status: SourceStatus): string {
  switch (status.state) {
    case 'connected':
      return 'Connected';
    case 'connecting':
      return status.retryAt ? `Connecting, retrying at ${utcTime(status.retryAt)}` : 'Connecting';
    case 'error':
      return status.retryAt ? `Error, retrying at ${utcTime(status.retryAt)}` : 'Error';
    default:
      return 'Disabled';
  }
}

/** A source's freshness: realtime, eod or delayed(<Go duration>). */
export function freshnessLabel(freshness: string): string {
  if (freshness === 'realtime') return 'Real-time';
  if (freshness === 'eod') return 'End of day';
  const delay = /^delayed\((.+)\)$/.exec(freshness)?.[1];
  return delay
    ? `Delayed ${delay.replace(/(\d[hm])0s$/, '$1').replace(/(\d)h0m$/, '$1h')}`
    : freshness;
}

const imported = (key: string) => key.startsWith('csv:');

/** Whether an instrument key's source is configured; instruments imported into csv: have none and need none. */
export const sourceConfigured = (sources: readonly { slug: string }[], key: string) =>
  imported(key) || sources.some((s) => s.slug === key.slice(0, key.indexOf(':')));

/** An instrument's freshness; imported bars never update, so, like end-of-day ones, they are never late. */
export const freshnessOf = (key: string, source?: { freshness: string }) =>
  imported(key) ? 'eod' : source?.freshness;
