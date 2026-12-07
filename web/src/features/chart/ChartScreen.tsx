// SPDX-License-Identifier: AGPL-3.0-only

import type { GetCandlesTf } from '../../api/generated/wickframe';
import { Indicators } from '../indicators';
import { LiveChart } from './LiveChart';
import { SourceAttribution } from './SourceAttribution';
import { SymbolSearch } from './SymbolSearch';
import { type ChartSearch, chartTypes, timeframes } from './search';

const typeNames = { candles: 'Candles', bars: 'Bars', line: 'Line', area: 'Area' };

/** The chart with its symbol search, timeframe, type and indicator pickers, and source attribution. */
export function ChartScreen({
  onChange,
  ...search
}: ChartSearch & { onChange: (next: ChartSearch) => void }) {
  const { symbol, tf, type = 'candles', volume = true, indicators = [] } = search;
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <SymbolSearch onSelect={(key) => onChange({ ...search, symbol: key })} />
        <span className="font-medium">{symbol}</span>
        <select
          aria-label="Timeframe"
          value={tf}
          onChange={(e) => onChange({ ...search, tf: e.target.value as GetCandlesTf })}
          className="rounded border px-2 py-1"
        >
          {timeframes.map((t) => (
            <option key={t} value={t}>
              {t}
            </option>
          ))}
        </select>
        <fieldset className="flex rounded-md border border-border">
          <legend className="sr-only">Chart type</legend>
          {chartTypes.map((t) => (
            <label
              key={t}
              className="cursor-pointer px-2 py-1 text-muted-foreground has-checked:bg-accent has-checked:text-accent-foreground has-focus-visible:outline-2 has-focus-visible:outline-accent has-focus-visible:outline-offset-2"
            >
              <input
                type="radio"
                name="chart-type"
                value={t}
                checked={type === t}
                onChange={() => onChange({ ...search, type: t })}
                className="sr-only"
              />
              {typeNames[t]}
            </label>
          ))}
        </fieldset>
        <label className="flex items-center gap-1">
          <input
            type="checkbox"
            checked={volume}
            onChange={(e) => onChange({ ...search, volume: e.target.checked ? undefined : false })}
            className="accent-accent"
          />
          Volume
        </label>
      </div>
      <Indicators
        indicators={indicators}
        onChange={(next) => onChange({ ...search, indicators: next })}
      />
      <LiveChart instrument={symbol} tf={tf} type={type} volume={volume} indicators={indicators} />
      <SourceAttribution instrument={symbol} />
    </div>
  );
}
