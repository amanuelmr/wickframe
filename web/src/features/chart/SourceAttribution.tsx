// SPDX-License-Identifier: AGPL-3.0-only

import { useListSources } from '../../api/generated/wickframe';
import { freshnessLabel, statusLabel } from '../sources';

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
      Data from {source.name} · {statusLabel(source.status)} · {freshnessLabel(source.freshness)}
      {source.coverage && `, ${source.coverage}`} ·{' '}
      <a href={source.termsURL} target="_blank" rel="noopener noreferrer" className="underline">
        Terms of use
      </a>
    </p>
  );
}
