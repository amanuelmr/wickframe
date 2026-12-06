// SPDX-License-Identifier: AGPL-3.0-only

import { useListSources } from '../../api/generated/wickframe';

/** Names the source of an instrument's data and links its terms of use (ADR-0006). */
export function SourceAttribution({ instrument }: { instrument: string }) {
  const sources = useListSources();
  const slug = instrument.slice(0, instrument.indexOf(':'));
  const source = sources.data?.items.find((s) => s.slug === slug);
  if (!source) return null;
  return (
    <p className="text-sm text-muted-foreground">
      Data from {source.name} ·{' '}
      <a href={source.termsURL} target="_blank" rel="noopener noreferrer" className="underline">
        Terms of use
      </a>
    </p>
  );
}
