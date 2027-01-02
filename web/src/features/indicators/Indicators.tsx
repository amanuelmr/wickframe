// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react';
import { type DescriptorCategory, useListIndicators } from '../../api/generated/wickframe';
import { IndicatorForm } from './IndicatorForm';
import {
  type ChartIndicator,
  defaultParams,
  indicatorKey,
  indicatorLabel,
  maxIndicators,
} from './spec';

const categoryNames: Record<DescriptorCategory, string> = {
  moving_average: 'Moving averages',
  volatility: 'Volatility and bands',
  momentum: 'Momentum',
  trend: 'Trend',
  volume: 'Volume',
  script: 'My scripts',
};

/** The chart's indicators, with a picker to add one and a form to edit each. */
export function Indicators({
  indicators,
  onChange,
}: {
  indicators: ChartIndicator[];
  onChange: (next: ChartIndicator[]) => void;
}) {
  const catalogue = useListIndicators().data?.indicators ?? [];
  const [editing, setEditing] = useState<number | null>(null);
  const descriptor = (id: string) => catalogue.find((d) => d.id === id);
  // Two indicators with the same key would be one series under two names.
  const save = (next: ChartIndicator[]) => {
    const keys = next.map(indicatorKey);
    onChange(next.filter((ind, i) => keys.indexOf(indicatorKey(ind)) === i));
  };
  const edited = editing === null ? undefined : indicators[editing];
  const editedDescriptor = edited && descriptor(edited.id);
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <select
          aria-label="Add indicator"
          value=""
          disabled={indicators.length >= maxIndicators}
          onChange={(e) => {
            const d = descriptor(e.target.value);
            if (d) save([...indicators, { id: d.id, params: defaultParams(d) }]);
          }}
          className="max-w-full rounded border px-2 py-1"
        >
          <option value="">
            {indicators.length >= maxIndicators ? `At most ${maxIndicators}` : 'Add indicator…'}
          </option>
          {[...new Set([...Object.keys(categoryNames), ...catalogue.map((d) => d.category)])].map(
            (category) => (
              // A category from a newer server is listed by its id.
              <optgroup
                key={category}
                label={categoryNames[category as DescriptorCategory] ?? category}
              >
                {catalogue
                  .filter((d) => d.category === category)
                  .map((d) => (
                    <option key={d.id} value={d.id}>
                      {d.name}
                    </option>
                  ))}
              </optgroup>
            ),
          )}
        </select>
        <ul className="flex flex-wrap gap-2">
          {indicators.map((ind, i) => {
            const label = indicatorLabel(descriptor(ind.id), ind);
            return (
              <li key={indicatorKey(ind)} className="flex items-center rounded border text-sm">
                <button
                  type="button"
                  onClick={() => setEditing(i)}
                  aria-label={`Edit ${label}`}
                  className="px-2 py-1"
                >
                  {label}
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setEditing(null);
                    onChange(indicators.filter((_, j) => j !== i));
                  }}
                  aria-label={`Remove ${label}`}
                  className="px-2 py-1"
                >
                  ×
                </button>
              </li>
            );
          })}
        </ul>
      </div>
      {edited && editedDescriptor && (
        <IndicatorForm
          key={indicatorKey(edited)}
          descriptor={editedDescriptor}
          params={edited.params}
          scale={edited.scale}
          onCancel={() => setEditing(null)}
          onSubmit={(params, scale) => {
            setEditing(null);
            save(
              indicators.map((ind, j) =>
                j === editing ? { id: ind.id, params, ...(scale && { scale }) } : ind,
              ),
            );
          }}
        />
      )}
    </div>
  );
}
