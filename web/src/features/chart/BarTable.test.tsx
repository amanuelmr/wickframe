// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen, within } from '@testing-library/react';
import { expect, it } from 'vitest';
import { BarTable, tableRows } from './BarTable';

const bar = (i: number) => ({
  t: Date.UTC(2027, 0, 4, 9, i),
  o: 1.1,
  h: 1.2,
  l: 1,
  c: 1.15 + i / 1000,
  v: 1500,
});

it('lists the bars newest first, with a header for each column and a time for each row', () => {
  render(<BarTable caption="fake:DEMO 1m, visible bars" bars={[bar(0), bar(1)]} decimals={4} />);
  const table = screen.getByRole('table', { name: 'fake:DEMO 1m, visible bars' });
  expect(
    within(table)
      .getAllByRole('columnheader')
      .map((h) => h.textContent),
  ).toEqual(['Time (UTC)', 'Open', 'High', 'Low', 'Close', 'Volume']);
  const rows = within(table).getAllByRole('row').slice(1);
  expect(within(rows[0] as HTMLElement).getByRole('rowheader').textContent).toBe(
    '2027-01-04 09:01',
  );
  expect(rows[0]?.textContent).toContain('1.1510');
});

it('shows only the newest rows of a long view, and says so', () => {
  render(
    <BarTable
      caption="visible bars"
      bars={Array.from({ length: tableRows + 5 }, (_, i) => bar(i))}
      decimals={2}
    />,
  );
  const table = screen.getByRole('table', {
    name: `visible bars, the newest ${tableRows} of ${tableRows + 5}`,
  });
  expect(within(table).getAllByRole('row')).toHaveLength(tableRows + 1);
});

it('adds a column for each output of each indicator, formatted as the legend formats it', () => {
  const macd = { key: 'm', label: 'MACD 12 26 9', outputs: ['macd', 'signal'], range: false };
  const vol = { key: 'v', label: 'Volume', outputs: ['volume'], volumes: ['volume'], range: false };
  render(
    <BarTable
      caption="with indicators"
      bars={[bar(0), bar(1)]}
      indicators={[
        { ind: macd, points: [{ t: bar(1).t, values: { macd: 0.123456, signal: null } }] },
        { ind: vol, points: [{ t: bar(1).t, values: { volume: 1_500_000 } }] },
      ]}
      decimals={4}
    />,
  );
  const table = screen.getByRole('table', { name: 'with indicators' });
  expect(
    within(table)
      .getAllByRole('columnheader')
      .slice(6)
      .map((h) => h.textContent),
  ).toEqual(['MACD 12 26 9 macd', 'MACD 12 26 9 signal', 'Volume']);
  const [newest, older] = within(table).getAllByRole('row').slice(1) as HTMLElement[];
  expect(
    within(newest as HTMLElement)
      .getAllByRole('cell')
      .slice(5)
      .map((c) => c.textContent),
  ).toEqual(['0.1235', '—', '1.5M']);
  expect(
    within(older as HTMLElement)
      .getAllByRole('cell')
      .slice(5)
      .map((c) => c.textContent),
  ).toEqual(['—', '—', '—']);
});
