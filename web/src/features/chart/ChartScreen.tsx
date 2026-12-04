// SPDX-License-Identifier: AGPL-3.0-only

import type { GetCandlesTf } from '../../api/generated/wickframe';
import { Indicators } from '../indicators';
import { LiveChart } from './LiveChart';
import { SourceAttribution } from './SourceAttribution';
import { SymbolSearch } from './SymbolSearch';
import { type ChartSearch, timeframes } from './search';

/** The chart with its symbol search, timeframe and indicator pickers, and source attribution. */
export function ChartScreen({
  symbol,
  tf,
  indicators = [],
  onChange,
}: ChartSearch & { onChange: (next: ChartSearch) => void }) {
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <SymbolSearch onSelect={(key) => onChange({ symbol: key, tf, indicators })} />
        <span className="font-medium">{symbol}</span>
        <select
          aria-label="Timeframe"
          value={tf}
          onChange={(e) => onChange({ symbol, tf: e.target.value as GetCandlesTf, indicators })}
          className="rounded border px-2 py-1"
        >
          {timeframes.map((t) => (
            <option key={t} value={t}>
              {t}
            </option>
          ))}
        </select>
      </div>
      <Indicators
        indicators={indicators}
        onChange={(next) => onChange({ symbol, tf, indicators: next })}
      />
      <LiveChart instrument={symbol} tf={tf} indicators={indicators} />
      <SourceAttribution instrument={symbol} />
    </div>
  );
}
