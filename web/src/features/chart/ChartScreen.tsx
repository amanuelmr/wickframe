// SPDX-License-Identifier: AGPL-3.0-only

import { type ReactNode, useEffect, useState } from 'react';
import {
  type GetCandlesTf,
  type GridSync as GridSyncFlags,
  LayoutDocGrid,
  type Pane,
  useListIndicators,
  useListSources,
} from '../../api/generated/wickframe';
import type { Drawing } from '../../chart/drawings/drawing';
import { useSetting } from '../../lib/settings';
import { AlertForm } from '../alerts';
import { Indicators } from '../indicators';
import { sourceConfigured } from '../sources';
import { WatchlistPanel } from '../watchlists/WatchlistPanel';
import { GridSync } from './grid-sync';
import { flushDrawings, LiveChart } from './LiveChart';
import { SourceAttribution } from './SourceAttribution';
import { SymbolSearch } from './SymbolSearch';
import { type ChartSearch, chartTypes, searchFromPane, timeframes } from './search';

const typeNames = { candles: 'Candles', bars: 'Bars', line: 'Line', area: 'Area' };
const syncNames: [keyof GridSyncFlags, string][] = [
  ['crosshair', 'Crosshair'],
  ['range', 'Time range'],
  ['symbol', 'Symbol'],
  ['interval', 'Interval'],
];
const gridClass: Record<LayoutDocGrid, string> = {
  '1': 'grid-cols-1',
  '2': 'grid-cols-2',
  '3': 'grid-cols-3',
  '4': 'grid-cols-4',
  '2x2': 'grid-cols-2',
};

/** A layout's grid of charts (FR-CHART-09): its panes, the one the toolbar edits, and what they share. */
export interface ChartGrid {
  grid: LayoutDocGrid;
  panes: Pane[];
  active: number;
  sync: GridSyncFlags;
  onActivate: (pane: number) => void;
  onGrid: (grid: LayoutDocGrid) => void;
  onSync: (sync: GridSyncFlags) => void;
  /** A pane other than the active one was panned or zoomed. */
  onPaneView: (pane: number, range: { from: number; to: number } | undefined) => void;
}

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
  grid,
  ...search
}: ChartSearch & {
  onChange: (next: ChartSearch) => void;
  layout: string;
  menu: ReactNode;
  grid?: ChartGrid | undefined;
} & Pick<Parameters<typeof LiveChart>[0], 'range' | 'onView' | 'onLoaded'>) {
  const { symbol, tf, type = 'candles', volume = true, scale, adjust, indicators = [] } = search;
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
  const [alerting, setAlerting] = useState<false | { drawing?: Drawing }>(false);
  const [sync] = useState(() => new GridSync());
  sync.crosshair = grid?.sync.crosshair === true;
  sync.range = grid?.sync.range === true;
  const many = grid !== undefined && grid.panes.length > 1;
  const height = !many ? 'h-[70vh]' : grid.grid === '2x2' ? 'h-[34vh]' : 'h-[60vh]';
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
          <select
            aria-label="Price adjustment"
            title="Adjust prices and indicators for splits, or for splits and dividends. Alerts use raw prices"
            value={adjust ?? 'raw'}
            onChange={(e) => {
              const { adjust: _, ...rest } = search;
              const a = e.target.value;
              onChange(a === 'split' || a === 'split_div' ? { ...rest, adjust: a } : rest);
            }}
            className="rounded border px-2 py-1"
          >
            <option value="raw">Raw prices</option>
            <option value="split">Split-adjusted</option>
            <option value="split_div">Split and dividend-adjusted</option>
          </select>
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
            aria-expanded={alerting !== false}
            onClick={() => setAlerting(alerting ? false : {})}
            className="rounded border border-border px-2 py-1"
          >
            Alert
          </button>
          {grid && (
            <select
              aria-label="Grid"
              value={grid.grid}
              onChange={(e) => grid.onGrid(e.target.value as LayoutDocGrid)}
              className="rounded border px-2 py-1"
            >
              {Object.values(LayoutDocGrid).map((g) => (
                <option key={g} value={g}>
                  {g === '1' ? '1 chart' : g === '2x2' ? '2×2 charts' : `${g} charts`}
                </option>
              ))}
            </select>
          )}
          {many && (
            <fieldset className="flex items-center gap-2">
              <legend className="sr-only">Sync the charts</legend>
              {syncNames.map(([k, name]) => (
                <label key={k} className="flex items-center gap-1">
                  <input
                    type="checkbox"
                    checked={grid.sync[k] === true}
                    onChange={(e) => {
                      const { [k]: _, ...rest } = grid.sync;
                      grid.onSync(e.target.checked ? { ...rest, [k]: true } : rest);
                    }}
                    className="accent-accent"
                  />
                  {name}
                </label>
              ))}
            </fieldset>
          )}
        </div>
        {alerting && (
          <AlertForm
            key={alerting.drawing?.id}
            symbol={symbol}
            tf={tf}
            indicators={indicators}
            adjusted={adjust !== undefined}
            onDone={() => setAlerting(false)}
            drawing={
              alerting.drawing && {
                layout,
                id: alerting.drawing.id,
                tool: alerting.drawing.tool,
                save: () => flushDrawings(layout),
              }
            }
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
          <div className={`grid gap-2 ${gridClass[grid?.grid ?? '1']}`}>
            {(grid?.panes ?? [undefined]).map((p, i) =>
              i === (grid?.active ?? 0) || !p ? (
                // biome-ignore lint/suspicious/noArrayIndexKey: a pane is its place in the grid
                <div key={i} className="flex min-w-0 flex-col gap-1">
                  {many && <PaneLabel symbol={symbol} tf={tf} active />}
                  <LiveChart
                    layout={layout}
                    instrument={symbol}
                    tf={tf}
                    type={type}
                    volume={volume}
                    scale={scale}
                    adjust={adjust}
                    indicators={indicators}
                    range={range}
                    height={height}
                    onAlert={(drawing) => setAlerting({ drawing })}
                    {...(many && { sync: { grid: sync, pane: i } })}
                    {...(onView && { onView })}
                    {...(onLoaded && { onLoaded })}
                  />
                  <SourceAttribution instrument={symbol} />
                </div>
              ) : (
                <div
                  // biome-ignore lint/suspicious/noArrayIndexKey: a pane is its place in the grid
                  key={i}
                  className="flex min-w-0 flex-col gap-1"
                  onPointerDownCapture={() => grid?.onActivate(i)}
                >
                  <PaneLabel symbol={p.instrument} tf={p.tf} onClick={() => grid?.onActivate(i)} />
                  <LiveChart
                    layout={layout}
                    instrument={p.instrument}
                    tf={p.tf as GetCandlesTf}
                    {...paneView(p)}
                    range={p.range}
                    height={height}
                    tools={false}
                    sync={{ grid: sync, pane: i }}
                    onView={(r) => grid?.onPaneView(i, r)}
                  />
                </div>
              ),
            )}
          </div>
        )}
      </div>
      {open && (
        <WatchlistPanel symbol={symbol} onPick={(key) => onChange({ ...search, symbol: key })} />
      )}
    </div>
  );
}

/** How a pane is drawn, as its chart takes it. */
function paneView(p: Pane) {
  const { type = 'candles', volume, scale, adjust, indicators = [] } = searchFromPane(p);
  return { type, volume: volume !== false, scale, adjust, indicators };
}

/** A grid pane's instrument and timeframe; a click makes the pane the one the toolbar edits. */
function PaneLabel({
  symbol,
  tf,
  active = false,
  onClick,
}: {
  symbol: string;
  tf: string;
  active?: boolean;
  onClick?: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className="self-start rounded border border-border px-2 py-0.5 text-muted-foreground text-xs aria-pressed:bg-accent aria-pressed:text-accent-foreground"
    >
      {symbol} · {tf}
    </button>
  );
}
