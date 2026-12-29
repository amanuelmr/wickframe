// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, test, vi } from 'vitest';
import type { Layout } from '../../api/generated/wickframe';
import { LayoutMenu } from './LayoutMenu';
import { LayoutStore, Refused } from './layout-store';

const layout = (id: string, name: string, more: Partial<Layout> = {}): Layout => ({
  id,
  name,
  access: 'owner',
  doc: {
    panes: [
      { instrument: 'binance:BTCUSDT', tf: '1h', type: 'candles', volume: true, indicators: [] },
    ],
  },
  schemaVersion: 1,
  default: false,
  drawings: 0,
  version: 1,
  createdAt: '2026-12-01T00:00:00Z',
  updatedAt: '2026-12-01T00:00:00Z',
  ...more,
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

/** The menu over a store of swing, with the API answering from the layouts given. */
function setup(
  layouts: Layout[],
  update = vi.fn(async (_: string, v: number, p: object) => ({
    ...(layouts[0] as Layout),
    ...p,
    version: v + 1,
  })),
) {
  const requests: { method: string; url: string; body?: unknown }[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      requests.push({ method, url, ...(init?.body && { body: JSON.parse(String(init.body)) }) });
      if (method === 'DELETE') return new Response(null, { status: 204 });
      const body = method === 'POST' ? JSON.parse(String(init?.body)) : { items: layouts };
      return new Response(JSON.stringify(body), {
        status: method === 'POST' ? 201 : 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }),
  );
  const swing = layouts[0] as Layout;
  const store = new LayoutStore(swing, { update });
  const onOpen = vi.fn();
  const flushDrawings = vi.fn(async () => {});
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <LayoutMenu store={store} onOpen={onOpen} flushDrawings={flushDrawings} />
    </QueryClientProvider>,
  );
  return { store, onOpen, flushDrawings, requests, update };
}

const toggle = () => document.querySelector('button[aria-haspopup]') as HTMLButtonElement;

test('names the layout, marks unsaved changes, and opens and closes by keyboard', async () => {
  const { store } = setup([layout('a', 'Swing BTC', { default: true }), layout('b', 'Day ETH')]);
  expect(toggle().textContent).toBe('Swing BTC▾');
  expect(screen.getByRole('status').textContent).toBe('Saved');
  act(() =>
    store.edit({
      panes: [
        { instrument: 'binance:ETHUSDT', tf: '1h', type: 'candles', volume: true, indicators: [] },
      ],
    }),
  );
  expect(screen.getByText('Unsaved changes')).toBeTruthy();
  expect(screen.getByRole('status').textContent).toBe('Saving…');

  toggle().focus();
  fireEvent.click(toggle());
  expect(toggle().getAttribute('aria-expanded')).toBe('true');
  await screen.findByRole('button', { name: 'Day ETH' });
  const current = screen.getByRole('button', { current: true });
  expect(current.textContent).toBe('Swing BTCdefault');
  expect(document.activeElement).toBe(current);
  fireEvent.keyDown(screen.getByRole('dialog', { name: 'Layouts' }), { key: 'Escape' });
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(document.activeElement).toBe(toggle());
});

test('opens another layout after saving the current one', async () => {
  const { onOpen } = setup([layout('a', 'Swing BTC'), layout('b', 'Day ETH')]);
  fireEvent.click(toggle());
  fireEvent.click(await screen.findByRole('button', { name: 'Day ETH' }));
  await waitFor(() => expect(onOpen).toHaveBeenCalledWith('b'));
});

test('renames the layout, saying so when the name is used', async () => {
  const update = vi.fn(async (_: string, v: number, p: { name?: string }) => {
    if (p.name === 'Day ETH') throw new Refused('a layout named "Day ETH" exists');
    return { ...layout('a', 'Swing BTC'), ...p, version: v + 1 };
  });
  setup([layout('a', 'Swing BTC'), layout('b', 'Day ETH')], update);
  fireEvent.click(toggle());
  fireEvent.click(screen.getByRole('button', { name: 'Rename…' }));
  const name = screen.getByRole('textbox', { name: 'New name' });
  expect(document.activeElement).toBe(name);
  fireEvent.change(name, { target: { value: 'Day ETH' } });
  fireEvent.submit(name);
  expect((await screen.findByRole('alert')).textContent).toBe('a layout named "Day ETH" exists');
  fireEvent.change(name, { target: { value: 'Swing' } });
  fireEvent.submit(name);
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(toggle().textContent).toMatch(/^Swing▾$/);
});

test('saves as a copy with the drawings, and opens it', async () => {
  const { onOpen, flushDrawings, requests } = setup([
    layout('a', 'Swing BTC'),
    layout('b', 'Day ETH'),
  ]);
  fireEvent.click(toggle());
  fireEvent.click(screen.getByRole('button', { name: 'Save as…' }));
  const name = screen.getByRole('textbox', { name: 'Name of the copy' });
  fireEvent.change(name, { target: { value: 'Swing copy' } });
  fireEvent.submit(name);
  await waitFor(() => expect(onOpen).toHaveBeenCalled());
  expect(flushDrawings).toHaveBeenCalled();
  const post = requests.find((r) => r.method === 'POST');
  expect(post?.body).toMatchObject({
    name: 'Swing copy',
    copyDrawingsFrom: 'a',
    doc: layout('a', '').doc,
  });
  expect(onOpen).toHaveBeenCalledWith((post?.body as { id: string } | undefined)?.id);
});

test('deletes the layout and its drawings after a confirm, then opens the new default', async () => {
  const { onOpen, flushDrawings, requests } = setup([
    layout('a', 'Swing BTC', { default: true, drawings: 12 }),
    layout('b', 'Day ETH', { updatedAt: '2026-12-02T00:00:00Z' }),
    layout('c', 'Old', { updatedAt: '2026-11-01T00:00:00Z' }),
  ]);
  fireEvent.click(toggle());
  await screen.findByRole('button', { name: 'Day ETH' });
  fireEvent.click(screen.getByRole('button', { name: 'Delete…' }));
  expect(screen.getByText('Delete “Swing BTC” and its 12 drawings?')).toBeTruthy();
  expect(requests.some((r) => r.method === 'DELETE')).toBe(false);
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
  await waitFor(() => expect(onOpen).toHaveBeenCalledWith('b'));
  expect(flushDrawings).toHaveBeenCalled();
  expect(requests.find((r) => r.method === 'DELETE')?.url).toBe('/api/v1/layouts/a');
});

test('cannot delete the only layout', async () => {
  setup([layout('a', 'Swing BTC', { default: true })]);
  fireEvent.click(toggle());
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Delete…' })).toHaveProperty('disabled', true),
  );
});
