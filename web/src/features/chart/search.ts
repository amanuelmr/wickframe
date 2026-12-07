// SPDX-License-Identifier: AGPL-3.0-only

import { GetCandlesTf } from '../../api/generated/wickframe';
import type { ChartType } from '../../chart/engine/candle-chart';
import { type ChartIndicator, parseIndicators } from '../indicators';

/**
 * The chart's URL search params: ?symbol=<instrument key>&tf=<timeframe>, the chart type
 * and volume=false when they are not the default candles with volume, and indicators, a
 * JSON list of {id, params} left out when empty.
 */
export interface ChartSearch {
  symbol: string;
  tf: GetCandlesTf;
  type?: ChartType;
  volume?: false | undefined;
  indicators?: ChartIndicator[];
}

export const chartTypes: ChartType[] = ['candles', 'bars', 'line', 'area'];

/** The timeframe codes, shortest first. */
export const timeframes = Object.values(GetCandlesTf);

/** Reads the chart's search params, falling back to the demo market in 1m. */
export function parseChartSearch(search: Record<string, unknown>): ChartSearch {
  const symbol =
    typeof search.symbol === 'string' && /^[^:]+:.+/.test(search.symbol)
      ? search.symbol
      : 'fake:DEMO';
  const tf = timeframes.find((t) => t === search.tf) ?? GetCandlesTf['1m'];
  const type = chartTypes.find((t) => t === search.type && t !== 'candles');
  const indicators = parseIndicators(search.indicators);
  return {
    symbol,
    tf,
    ...(type && { type }),
    ...(search.volume === false && { volume: false as const }),
    ...(indicators.length > 0 && { indicators }),
  };
}
