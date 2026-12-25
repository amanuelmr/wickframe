// SPDX-License-Identifier: AGPL-3.0-only

import { type ReactNode, useEffect, useState } from 'react';
import {
  type GetCandlesTf,
  useListIndicators,
  useListSources,
} from '../../api/generated/wickframe';
import { useSetting } from '../../lib/settings';
import { AlertForm } from '../alerts';
import { Indicators } from '../indicators';
import { sourceConfigured } from '../sources';
import { WatchlistPanel } from '../watchlists/WatchlistPanel';
import { LiveChart } from './LiveChart';
import { SourceAttribution } from './SourceAttribution';
import { SymbolSearch } from './SymbolSearch';
import { type ChartSearch, chartTypes, timeframes } from './search';

const typeNames = { candles: 'Candles', bars: 'Bars', line: 'Line', area: 'Area' };
const scales = [
  ['linear', 'Linear', 'Linear'],
  ['log', 'Log', 'Logarithmic'],
  ['percent', '%', 'Percentage'],
] as const;

/**
 * A layout's chart with its menu, symbol search, timeframe, type and indicator pickers,
 * and source attribution. An instrument whose source is not configured is not charted.
 */
export function ChartScreen({
  onChange,
  layout,
  menu,
  range,
  onView,
  onLoaded,
  ...search
}: ChartSearch & {
  onChange: (next: ChartSearch) => void;
  layout: string;
  menu: ReactNode;
} & Pick<Parameters<typeof LiveChart>[0], 'range' | 'onView' | 'onLoaded'>) {
  const { symbol, tf, type = 'candles', volume = true, scale, indicators = [] } = search;
  const catalogue = useListIndicators().data?.indicators;
  // An indicator drawing volume replaces the volume under the price (10-frontend §2).
  const volumeShown = indicators.some((ind) =>
    catalogue?.find((d) => d.id === ind.id)?.outputs.some((o) => o.kind === 'volume'),
  );
  const slug = symbol.slice(0, symbol.indexOf(':'));
  const sources = useListSources().data?.items;
  const missing = sources !== undefined && !sourceConfigured(sources, symbol);
  const [panel, setPanel] = useSetting('wickframe.watchlistPanel', 'closed');
  const open = panel === 'open';
  const [alerting, setAlerting] = useState(false);
  useEffect(() => {
    const toggle = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== 'w' || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
      const t = e.target as HTMLElement;
      if (t.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])'))
        return;
      // A drawing tool being placed takes the keyboard.
      if (document.querySelector('[aria-label="Drawing tools"] [aria-pressed="true"]')) return;
      e.preventDefault();
      setPanel(open ? 'closed' : 'open');
    };
    window.addEventListener('keydown', toggle);
    return () => window.removeEventListener('keydown', toggle);
  }, [open, setPanel]);
  return (
    <div className="flex gap-3">
      <div className="flex min-w-0 flex-1 flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          {menu}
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
          <label
            className="flex items-center gap-1"
            title={volumeShown ? 'Shown by the Volume indicator' : undefined}
          >
            <input
              type="checkbox"
              checked={volume}
              disabled={volumeShown}
              onChange={(e) =>
                onChange({ ...search, volume: e.target.checked ? undefined : false })
              }
              className="accent-accent"
            />
            Volume
          </label>
          <fieldset className="flex rounded-md border border-border">
            <legend className="sr-only">Price scale</legend>
            {scales.map(([m, label, name]) => (
              <label
                key={m}
                title={`${name} scale`}
                className="cursor-pointer px-2 py-1 text-muted-foreground has-checked:bg-accent has-checked:text-accent-foreground has-focus-visible:outline-2 has-focus-visible:outline-accent has-focus-visible:outline-offset-2"
              >
                <input
                  type="radio"
                  name="price-scale"
                  value={m}
                  aria-label={`${name} scale`}
                  checked={(scale ?? 'linear') === m}
                  onChange={() => {
                    const { scale: _, ...rest } = search;
                    onChange(m === 'linear' ? rest : { ...rest, scale: m });
                  }}
                  className="sr-only"
                />
                {label}
              </label>
            ))}
          </fieldset>
          <button
            type="button"
            aria-pressed={open}
            aria-keyshortcuts="W"
            title="Watchlist (W)"
            onClick={() => setPanel(open ? 'closed' : 'open')}
            className="rounded border border-border px-2 py-1 aria-pressed:bg-accent aria-pressed:text-accent-foreground"
          >
            Watchlist
          </button>
          <button
            type="button"
            aria-expanded={alerting}
            onClick={() => setAlerting(!alerting)}
            className="rounded border border-border px-2 py-1"
          >
            Alert
          </button>
        </div>
        {alerting && (
          <AlertForm
            symbol={symbol}
            tf={tf}
            indicators={indicators}
            onDone={() => setAlerting(false)}
          />
        )}
        <Indicators
          indicators={indicators}
          onChange={(next) => onChange({ ...search, indicators: next })}
        />
        {missing ? (
          <p role="status" className="rounded-md border border-border px-3 py-2">
            The source “{slug}” is not configured, so {symbol} cannot be shown. Pick another
            instrument with the symbol search; the drawings on {symbol} are kept.
          </p>
        ) : (
          <>
            <LiveChart
              layout={layout}
              instrument={symbol}
              tf={tf}
              type={type}
              volume={volume}
              scale={scale}
              indicators={indicators}
              range={range}
              {...(onView && { onView })}
              {...(onLoaded && { onLoaded })}
            />
            <SourceAttribution instrument={symbol} />
          </>
        )}
      </div>
      {open && (
        <WatchlistPanel symbol={symbol} onPick={(key) => onChange({ ...search, symbol: key })} />
      )}
    </div>
  );
}
