// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import type { Descriptor } from '../../api/generated/wickframe';
import { IndicatorForm } from './IndicatorForm';
import { Indicators } from './Indicators';
import type { ChartIndicator } from './spec';

const rsi: Descriptor = {
  id: 'rsi',
  name: 'Relative Strength Index',
  shortName: 'RSI',
  category: 'momentum',
  version: 1,
  params: [
    {
      id: 'length',
      title: 'Length',
      schema: { title: 'Length', type: 'integer', default: 14, minimum: 2, maximum: 500 },
    },
    {
      id: 'source',
      title: 'Source',
      schema: { title: 'Source', type: 'string', default: 'close', enum: ['close', 'hl2'] },
    },
  ],
  outputs: [{ id: 'rsi', kind: 'line' }],
  pane: 'separate',
  levels: [30, 70],
  range: [0, 100],
  reference: { doc: 'internal/indicator/docs/rsi.md' },
};

const sma: Descriptor = {
  ...rsi,
  id: 'sma',
  name: 'Simple Moving Average',
  shortName: 'SMA',
  category: 'moving_average',
  pane: 'overlay',
  levels: [],
  params: [
    {
      id: 'length',
      title: 'Length',
      schema: { title: 'Length', type: 'integer', default: 9, minimum: 1, maximum: 1000 },
    },
  ],
};

beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async () =>
        new Response(JSON.stringify({ indicators: [sma, rsi] }), {
          headers: { 'Content-Type': 'application/json' },
        }),
    ),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test('the settings form has a field per param, in descriptor order, from its schema', () => {
  const onSubmit = vi.fn();
  render(
    <IndicatorForm
      descriptor={rsi}
      params={{ length: 21, source: 'hl2' }}
      onSubmit={onSubmit}
      onCancel={() => {}}
    />,
  );
  const fields = screen.getAllByRole('spinbutton').concat(screen.getAllByRole('combobox'));
  const labels = Array.from(document.querySelectorAll('label')).map(
    (l) => l.firstChild?.textContent,
  );
  // RSI has a pane of its own, so its scale too.
  expect(labels).toEqual(['Length', 'Source', 'Scale']);
  const [length, source] = fields as [HTMLInputElement, HTMLSelectElement];
  expect(length.value).toBe('21');
  expect([length.min, length.max]).toEqual(['2', '500']);
  expect(Array.from(source.options).map((o) => o.value)).toEqual(['close', 'hl2']);
  expect(source.value).toBe('hl2');

  fireEvent.change(length, { target: { value: '7' } });
  fireEvent.change(source, { target: { value: 'close' } });
  fireEvent.change(screen.getByLabelText('Scale'), { target: { value: 'log' } });
  fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
  expect(onSubmit).toHaveBeenCalledWith({ length: 7, source: 'close' }, 'log');
});

test('a number param takes a fraction', () => {
  const onSubmit = vi.fn();
  const bands: Descriptor = {
    ...sma,
    params: [
      {
        id: 'mult',
        title: 'Multiplier',
        schema: { title: 'Multiplier', type: 'number', default: 2, minimum: 0.1, maximum: 10 },
      },
    ],
  };
  render(<IndicatorForm descriptor={bands} params={{}} onSubmit={onSubmit} onCancel={() => {}} />);
  const mult = screen.getByRole('spinbutton') as HTMLInputElement;
  expect([mult.value, mult.step, mult.min, mult.max]).toEqual(['2', 'any', '0.1', '10']);
  fireEvent.change(mult, { target: { value: '2.5' } });
  fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
  expect(onSubmit).toHaveBeenCalledWith({ mult: 2.5 }, undefined);
  expect(screen.queryByLabelText('Scale')).toBeNull();
});

function Harness({ initial = [] }: { initial?: ChartIndicator[] }) {
  const [indicators, setIndicators] = useState(initial);
  return (
    <>
      <Indicators indicators={indicators} onChange={setIndicators} />
      <output data-testid="url">{JSON.stringify(indicators)}</output>
    </>
  );
}

function renderHarness(initial?: ChartIndicator[]) {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Harness {...(initial && { initial })} />
    </QueryClientProvider>,
  );
}

const listed = () => JSON.parse(screen.getByTestId('url').textContent ?? '[]');

test('adding an indicator lists it with its default params, and removing it drops it', async () => {
  renderHarness();
  const picker = screen.getByRole('combobox', { name: 'Add indicator' });
  await screen.findByRole('option', { name: 'Relative Strength Index' });

  fireEvent.change(picker, { target: { value: 'rsi' } });
  fireEvent.change(picker, { target: { value: 'sma' } });
  expect(listed()).toEqual([
    { id: 'rsi', params: { length: 14, source: 'close' } },
    { id: 'sma', params: { length: 9 } },
  ]);
  expect(screen.getByRole('button', { name: 'Edit RSI 14 close' })).toBeDefined();

  fireEvent.click(screen.getByRole('button', { name: 'Remove RSI 14 close' }));
  expect(listed()).toEqual([{ id: 'sma', params: { length: 9 } }]);
  expect(screen.queryByRole('button', { name: 'Edit RSI 14 close' })).toBeNull();
});

test('editing an indicator changes its params in place', async () => {
  renderHarness([
    { id: 'sma', params: { length: 20 } },
    { id: 'rsi', params: { length: 14, source: 'close' } },
  ]);
  fireEvent.click(await screen.findByRole('button', { name: 'Edit SMA 20' }));
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Length' }), { target: { value: '50' } });
  fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
  expect(listed()).toEqual([
    { id: 'sma', params: { length: 50 } },
    { id: 'rsi', params: { length: 14, source: 'close' } },
  ]);
  expect(screen.queryByRole('form')).toBeNull();
});

test('an indicator in a category the picker does not know is listed under that category', async () => {
  const pattern = {
    ...sma,
    id: 'doji',
    name: 'Doji',
    category: 'pattern' as Descriptor['category'],
  };
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Response.json({ indicators: [sma, pattern] })),
  );
  renderHarness();
  const doji = await screen.findByRole('option', { name: 'Doji' });
  expect(doji.closest('optgroup')?.label).toBe('pattern');
});

test('no more indicators can be added after ten', async () => {
  renderHarness(Array.from({ length: 10 }, (_, i) => ({ id: 'sma', params: { length: i + 1 } })));
  await screen.findByRole('option', { name: 'Simple Moving Average' });
  expect(
    (screen.getByRole('combobox', { name: 'Add indicator' }) as HTMLSelectElement).disabled,
  ).toBe(true);
});

test('an indicator in a pane of its own keeps the scale picked for it, and its params', async () => {
  renderHarness([{ id: 'rsi', params: { length: 14, source: 'close' } }]);
  fireEvent.click(await screen.findByRole('button', { name: 'Edit RSI 14 close' }));
  fireEvent.change(screen.getByLabelText('Scale'), { target: { value: 'percent' } });
  fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
  expect(listed()).toEqual([
    { id: 'rsi', params: { length: 14, source: 'close' }, scale: 'percent' },
  ]);
});
