// SPDX-License-Identifier: AGPL-3.0-only

import type { Descriptor } from '../../api/generated/wickframe';
import type { ScaleMode } from '../../chart/engine/candle-chart';

/** An indicator on the chart, as kept in the URL, with its own pane's scale when not linear. */
export interface ChartIndicator {
  id: string;
  params: Record<string, unknown>;
  scale?: Exclude<ScaleMode, 'linear'>;
}

/** A scale as kept: absent when linear or unknown. */
export const keptScale = (s: unknown): Exclude<ScaleMode, 'linear'> | undefined =>
  s === 'log' || s === 'percent' ? s : undefined;

/** The most indicators the server computes for one chart. */
export const maxIndicators = 10;

/** Identifies an indicator on the chart by its id and params, in a stable order. */
export function indicatorKey({ id, params }: ChartIndicator): string {
  const pairs = Object.keys(params)
    .sort()
    .map((k) => `${k}=${String(params[k])}`);
  return [id, ...pairs].join(':');
}

/** The params of an indicator with their defaults. */
export function defaultParams(d: Descriptor): Record<string, unknown> {
  return Object.fromEntries(d.params.map((p) => [p.id, p.schema.default]));
}

/** A short label such as "RSI 14 close", with the params in descriptor order. */
export function indicatorLabel(d: Descriptor | undefined, ind: ChartIndicator): string {
  const values = d ? d.params.map((p) => ind.params[p.id]) : Object.values(ind.params);
  return [d?.shortName ?? ind.id, ...values.filter((v) => v !== undefined)].join(' ');
}

/** Reads the indicators from the URL, dropping malformed and repeated ones. */
export function parseIndicators(raw: unknown): ChartIndicator[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const out: ChartIndicator[] = [];
  for (const item of raw) {
    if (typeof item?.id !== 'string') continue;
    const params =
      typeof item.params === 'object' && item.params !== null && !Array.isArray(item.params)
        ? (item.params as Record<string, unknown>)
        : {};
    const scale = keptScale(item.scale);
    const ind = { id: item.id, params, ...(scale && { scale }) };
    const key = indicatorKey(ind);
    if (seen.has(key) || out.length === maxIndicators) continue;
    seen.add(key);
    out.push(ind);
  }
  return out;
}
