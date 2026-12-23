// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from 'vitest';
import type { WatchlistSection } from '../../api/generated/wickframe';
import { addRow, deleteSection, lines, moveRow, moveSection, stepRow } from './edit';

const list: WatchlistSection[] = [
  { name: '', items: ['a:1', 'a:2'] },
  { name: 'Alts', items: ['b:1', 'a:1'] },
  { name: 'Empty', items: [] },
];

const shown = (sections: WatchlistSection[]) =>
  lines(sections).map((l) => (l.kind === 'header' ? `# ${l.name}` : l.key));

test('lines put each named section header before its rows', () => {
  expect(shown(list)).toEqual(['a:1', 'a:2', '# Alts', 'b:1', 'a:1', '# Empty']);
});

test('a row steps within its section and past a header into the next one', () => {
  expect(shown(stepRow(list, { section: 0, index: 0 }, 1)?.sections ?? [])).toEqual([
    'a:2',
    'a:1',
    '# Alts',
    'b:1',
    'a:1',
    '# Empty',
  ]);
  const down = stepRow(list, { section: 1, index: 1 }, 1);
  expect(down && { section: down.section, index: down.index }).toEqual({ section: 2, index: 0 });
  expect(shown(down?.sections ?? [])).toEqual(['a:1', 'a:2', '# Alts', 'b:1', '# Empty', 'a:1']);
  const up = stepRow(list, { section: 1, index: 0 }, -1);
  expect(shown(up?.sections ?? [])).toEqual(['a:1', 'a:2', 'b:1', '# Alts', 'a:1', '# Empty']);
});

test('a row does not step past either end, nor into a section holding its instrument', () => {
  expect(stepRow(list, { section: 0, index: 0 }, -1)).toBeUndefined();
  const last: WatchlistSection[] = [{ name: '', items: ['a:1'] }];
  expect(stepRow(last, { section: 0, index: 0 }, 1)).toBeUndefined();
  // a:1 cannot move into a section that already holds it.
  const dup: WatchlistSection[] = [
    { name: '', items: ['a:1'] },
    { name: 'X', items: ['a:1'] },
  ];
  expect(stepRow(dup, { section: 1, index: 0 }, -1)).toBeUndefined();
  expect(moveRow(dup, { section: 0, index: 0 }, { section: 1 })).toBe(dup);
});

test('named sections move among themselves; the first stays first', () => {
  expect(shown(moveSection(list, 2, 1))).toEqual(['a:1', 'a:2', '# Empty', '# Alts', 'b:1', 'a:1']);
  expect(moveSection(list, 1, 0)).toBe(list);
  expect(shown(deleteSection(list, 1))).toEqual(['a:1', 'a:2', '# Empty']);
  expect(deleteSection(list, 0)).toBe(list);
});

test('adding an instrument a section holds changes nothing', () => {
  expect(shown(addRow(list, 'a:2'))).toEqual(shown(list));
  expect(shown(addRow(list, 'c:1', 2))).toEqual([...shown(list), 'c:1']);
});
