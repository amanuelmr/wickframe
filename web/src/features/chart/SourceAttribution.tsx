// SPDX-License-Identifier: AGPL-3.0-only

import { type Source, useListSources } from '../../api/generated/wickframe';
import { openExternal } from '../../lib/external';
import { freshnessLabel, statusLabel } from '../sources';

/** Where a chart's data is from, with its status and freshness, as the chart says it. */
export const attributionText = (source: Source) =>
  `Data from ${source.name} · ${statusLabel(source.status)} · ${freshnessLabel(source.freshness)}${source.coverage ? `, ${source.coverage}` : ''}`;

/**
 * Names the source of an instrument's data with its status and freshness (FR-DATA-13), and
 * links its terms of use (ADR-0006).
 */
export function SourceAttribution({ instrument }: { instrument: string }) {
  const sources = useListSources({ query: { refetchInterval: 5_000 } });
  const slug = instrument.slice(0, instrument.indexOf(':'));
  const source = sources.data?.items.find((s) => s.slug === slug);
  if (!source) return null;
  return (
    <p className="text-sm text-muted-foreground">
      {attributionText(source)} ·{' '}
      <a
        href={source.termsURL}
        target="_blank"
        rel="noopener noreferrer"
        onClick={openExternal}
        className="underline"
      >
        Terms of use
      </a>
    </p>
  );
}
