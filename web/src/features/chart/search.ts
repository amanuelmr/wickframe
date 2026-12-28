// SPDX-License-Identifier: AGPL-3.0-only

import { GetCandlesTf, type Pane } from '../../api/generated/wickframe';
import type { ChartType, ScaleMode } from '../../chart/engine/candle-chart';
import { type ChartIndicator, keptScale, parseIndicators } from '../indicators';

/**
 * The chart's URL search params: ?symbol=<instrument key>&tf=<timeframe>, the chart type
 * and volume=false when they are not the default candles with volume, the price pane's
 * scale when not linear, adjust when prices are adjusted for splits or dividends, and
 * indicators, a JSON list of {id, params, scale} left out when empty.
 */
export interface ChartSearch {
  symbol: string;
  tf: GetCandlesTf;
  type?: ChartType;
  volume?: false | undefined;
  scale?: Exclude<ScaleMode, 'linear'>;
  adjust?: Adjust;
  indicators?: ChartIndicator[];
}

/** How prices are adjusted for corporate actions, when not raw. */
export type Adjust = 'split' | 'split_div';

const adjusts: Adjust[] = ['split', 'split_div'];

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
  const scale = keptScale(search.scale);
  const adjust = adjusts.find((a) => a === search.adjust);
  return {
    symbol,
    tf,
    ...(type && { type }),
    ...(search.volume === false && { volume: false as const }),
    ...(scale && { scale }),
    ...(adjust && { adjust }),
    ...(indicators.length > 0 && { indicators }),
  };
}

/** The search params that show a layout's pane. */
export function searchFromPane(p: Pane): ChartSearch {
  return parseChartSearch({
    symbol: p.instrument,
    tf: p.tf,
    type: p.type,
    volume: p.volume,
    scale: p.scale,
    adjust: p.adjust,
    indicators: p.indicators,
  });
}

/** The pane a chart's search params show, keeping prev's range on the same instrument and timeframe. */
export function paneFromSearch(s: ChartSearch, prev: Pane | undefined): Pane {
  const kept = prev?.instrument === s.symbol && prev.tf === s.tf ? prev.range : undefined;
  return {
    instrument: s.symbol,
    tf: s.tf,
    type: s.type ?? 'candles',
    volume: s.volume !== false,
    ...(s.scale && { scale: s.scale }),
    ...(s.adjust && { adjust: s.adjust }),
    indicators: s.indicators ?? [],
    ...(kept && { range: kept }),
  };
}
