// SPDX-License-Identifier: AGPL-3.0-only

import type { Bar, IndicatorPoint } from '../../chart/engine/candle-chart';
import { formatPrice, formatVolume } from '../../lib/format';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { formatIndicator, type ReadoutIndicator } from './readout';

/** The most rows the table shows, the newest; more would slow a screen reader to a crawl. */
export const tableRows = 500;

/** An indicator shown on the chart, with its values. */
export interface TableIndicator {
  ind: ReadoutIndicator;
  points: readonly IndicatorPoint[];
}

/**
 * The chart's visible bars and their indicator values as a table, newest first: its text
 * alternative (WCAG 1.1.1).
 */
export function BarTable({
  caption,
  bars,
  indicators = [],
  decimals,
}: {
  caption: string;
  bars: readonly Bar[];
  indicators?: readonly TableIndicator[];
  decimals: number;
}) {
  const rows = bars.slice(-tableRows).reverse();
  const columns = indicators.flatMap(({ ind, points }) => {
    const at = new Map(points.map((p) => [p.t, p.values]));
    return ind.outputs.map((output) => ({
      key: `${ind.key} ${output}`,
      title: ind.outputs.length > 1 ? `${ind.label} ${output}` : ind.label,
      value: (t: number) => formatIndicator(ind, output, at.get(t)?.[output], decimals),
    }));
  });
  return (
    <ScrollRegion label={caption} className="max-h-96 overflow-y-auto rounded border border-border">
      <table className="num w-full text-right text-sm">
        <caption className="p-2 text-left text-muted-foreground">
          {caption}
          {bars.length > rows.length && `, the newest ${rows.length} of ${bars.length}`}
        </caption>
        <thead className="sticky top-0 bg-surface">
          <tr>
            {['Time (UTC)', 'Open', 'High', 'Low', 'Close', 'Volume'].map((h) => (
              <th key={h} scope="col" className="px-2 py-1 font-medium first:text-left">
                {h}
              </th>
            ))}
            {columns.map((c) => (
              <th key={c.key} scope="col" className="px-2 py-1 font-medium">
                {c.title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((b) => (
            <tr key={b.t} className="border-border border-t">
              <th scope="row" className="px-2 py-0.5 text-left font-normal">
                {new Date(b.t).toISOString().slice(0, 16).replace('T', ' ')}
              </th>
              <td className="px-2 py-0.5">{formatPrice(b.o, decimals)}</td>
              <td className="px-2 py-0.5">{formatPrice(b.h, decimals)}</td>
              <td className="px-2 py-0.5">{formatPrice(b.l, decimals)}</td>
              <td className="px-2 py-0.5">{formatPrice(b.c, decimals)}</td>
              <td className="px-2 py-0.5">{formatVolume(b.v)}</td>
              {columns.map((c) => (
                <td key={c.key} className="px-2 py-0.5">
                  {c.value(b.t)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </ScrollRegion>
  );
}
