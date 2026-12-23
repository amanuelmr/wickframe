// SPDX-License-Identifier: AGPL-3.0-only

import type { WatchlistSection } from '../../api/generated/wickframe';

/** A row or a section's header, as the list shows them in order. */
export type Line =
  | { kind: 'header'; section: number; name: string }
  | { kind: 'row'; section: number; index: number; key: string };

/** The lines of sections: each named section's header before its rows. */
export function lines(sections: WatchlistSection[]): Line[] {
  return sections.flatMap((s, section) => [
    ...(section > 0 ? [{ kind: 'header' as const, section, name: s.name }] : []),
    ...s.items.map((key, index) => ({ kind: 'row' as const, section, index, key })),
  ]);
}

const copy = (sections: WatchlistSection[]) =>
  sections.map((s) => ({ name: s.name, items: [...s.items] }));

/** Adds key at the end of a section, unless it is already there. */
export function addRow(sections: WatchlistSection[], key: string, section = 0): WatchlistSection[] {
  const out = copy(sections);
  const s = out[section];
  if (s && !s.items.includes(key)) s.items.push(key);
  return out;
}

export function removeRow(
  sections: WatchlistSection[],
  section: number,
  index: number,
): WatchlistSection[] {
  const out = copy(sections);
  out[section]?.items.splice(index, 1);
  return out;
}

/**
 * Moves a row to index in a section, or to its end without index. A row moved into a
 * section already holding its instrument replaces nothing and goes nowhere.
 */
export function moveRow(
  sections: WatchlistSection[],
  from: { section: number; index: number },
  to: { section: number; index?: number },
): WatchlistSection[] {
  const out = copy(sections);
  const key = out[from.section]?.items[from.index];
  const target = out[to.section];
  if (key === undefined || !target) return sections;
  if (from.section !== to.section && target.items.includes(key)) return sections;
  out[from.section]?.items.splice(from.index, 1);
  target.items.splice(to.index ?? target.items.length, 0, key);
  return out;
}

/**
 * Moves a row one line up or down: within its section, or past a header into the end
 * of the section above or the start of the one below. Returns where it went, or
 * nothing if it cannot move.
 */
export function stepRow(
  sections: WatchlistSection[],
  at: { section: number; index: number },
  by: -1 | 1,
): { sections: WatchlistSection[]; section: number; index: number } | undefined {
  const items = sections[at.section]?.items ?? [];
  let to: { section: number; index: number } | undefined;
  if (at.index + by >= 0 && at.index + by < items.length)
    to = { section: at.section, index: at.index + by };
  else if (by < 0 && at.section > 0)
    to = { section: at.section - 1, index: sections[at.section - 1]?.items.length ?? 0 };
  else if (by > 0 && at.section + 1 < sections.length) to = { section: at.section + 1, index: 0 };
  if (!to) return undefined;
  const next = moveRow(sections, at, to);
  return next === sections ? undefined : { sections: next, ...to };
}

/** Moves a named section to another place among the named ones; the first stays first. */
export function moveSection(
  sections: WatchlistSection[],
  from: number,
  to: number,
): WatchlistSection[] {
  if (from < 1 || to < 1 || to >= sections.length || from === to) return sections;
  const out = copy(sections);
  const [s] = out.splice(from, 1);
  if (s) out.splice(to, 0, s);
  return out;
}

export function addSection(sections: WatchlistSection[], name: string): WatchlistSection[] {
  return [...copy(sections), { name, items: [] }];
}

export function renameSection(
  sections: WatchlistSection[],
  section: number,
  name: string,
): WatchlistSection[] {
  const out = copy(sections);
  if (section > 0 && out[section]) out[section].name = name;
  return out;
}

/** Deletes a named section with its rows. */
export function deleteSection(sections: WatchlistSection[], section: number): WatchlistSection[] {
  if (section < 1) return sections;
  const out = copy(sections);
  out.splice(section, 1);
  return out;
}
