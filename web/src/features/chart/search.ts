// SPDX-License-Identifier: AGPL-3.0-only

import { GetCandlesTf } from '../../api/generated/wickframe';
import { type ChartIndicator, parseIndicators } from '../indicators';

/**
 * The chart's URL search params: ?symbol=<instrument key>&tf=<timeframe>,
 * and indicators, a JSON list of {id, params} left out when empty.
 */
export interface ChartSearch {
  symbol: string;
  tf: GetCandlesTf;
  indicators?: ChartIndicator[];
}

/** The timeframe codes, shortest first. */
export const timeframes = Object.values(GetCandlesTf);

/** Reads the chart's search params, falling back to the demo market in 1m. */
export function parseChartSearch(search: Record<string, unknown>): ChartSearch {
  const symbol =
    typeof search.symbol === 'string' && /^[^:]+:.+/.test(search.symbol)
      ? search.symbol
      : 'fake:DEMO';
  const tf = timeframes.find((t) => t === search.tf) ?? GetCandlesTf['1m'];
  const indicators = parseIndicators(search.indicators);
  return { symbol, tf, ...(indicators.length > 0 && { indicators }) };
}
