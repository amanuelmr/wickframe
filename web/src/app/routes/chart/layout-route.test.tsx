// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act, cleanup, render, waitFor } from '@testing-library/react';
import { afterEach, expect, test, vi } from 'vitest';
import type { Layout } from '../../../api/generated/wickframe';
import { routeTree } from '../../routeTree.gen';

// The chart has tests of its own and needs a socket; this one only says it loaded.
const chart = vi.hoisted(() => ({ loaded: undefined as (() => void) | undefined }));
vi.mock('../../../features/chart/LiveChart', () => ({
  LiveChart: ({ onLoaded }: { onLoaded?: () => void }) => {
    chart.loaded = onLoaded;
    return null;
  },
  flushDrawings: async () => {},
}));

const stored: Layout = {
  id: '019b3a00-0000-7000-8000-0000000000a1',
  name: 'Swing',
  access: 'owner',
  doc: {
    panes: [
      { instrument: 'binance:BTCUSDT', tf: '1h', type: 'line', volume: true, indicators: [] },
    ],
  },
  schemaVersion: 1,
  default: true,
  drawings: 0,
  version: 1,
  createdAt: '',
  updatedAt: '',
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  chart.loaded = undefined;
});

function open(path: string) {
  const patches: unknown[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      let body: unknown = { items: [] };
      if (url === '/api/v1/session') body = { mode: 'personal', setupRequired: false };
      if (url.startsWith('/api/v1/layouts'))
        body = url.includes('/layouts/') ? stored : { items: [stored] };
      if (init?.method === 'PATCH') {
        patches.push(JSON.parse(String(init.body)));
        body = { ...stored, ...JSON.parse(String(init.body)), version: 2 };
      }
      return new Response(JSON.stringify(body), {
        headers: { 'Content-Type': 'application/json' },
      });
    }),
  );
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { router, patches };
}

test('the start opens the default layout, which shows its own chart', async () => {
  const { router, patches } = open('/');
  await waitFor(() =>
    expect(router.state.location.href).toBe(
      `/chart/${stored.id}?symbol=binance%3ABTCUSDT&tf=1h&type=line`,
    ),
  );
  act(() => chart.loaded?.());
  await new Promise((r) => setTimeout(r, 700));
  expect(patches).toEqual([]);
});

test('a link names a chart that is saved in the layout only once it has loaded', async () => {
  const { router, patches } = open(`/?symbol=binance:ETHUSDT&tf=4h`);
  await waitFor(() => expect(router.state.location.pathname).toBe(`/chart/${stored.id}`));
  expect(router.state.location.search).toEqual({ symbol: 'binance:ETHUSDT', tf: '4h' });
  await waitFor(() => expect(chart.loaded).toBeDefined());
  await new Promise((r) => setTimeout(r, 700));
  expect(patches).toEqual([]);
  act(() => chart.loaded?.());
  await waitFor(() =>
    expect(patches).toEqual([
      {
        doc: {
          panes: [
            {
              instrument: 'binance:ETHUSDT',
              tf: '4h',
              type: 'candles',
              volume: true,
              indicators: [],
            },
          ],
        },
      },
    ]),
  );
});
