// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, render, screen } from '@testing-library/react';
import { afterEach, expect, test, vi } from 'vitest';
import { LiveChart } from './LiveChart';
import { SourceAttribution } from './SourceAttribution';

// The chart engine draws on a canvas, which jsdom lacks.
vi.mock('../../chart/engine/candle-chart', () => ({
  createCandleChart: () => ({
    setData() {},
    update() {},
    destroy() {},
    onViewChange() {},
    bars: () => [],
    nearStart: () => false,
  }),
}));

class FakeSocket {
  static readonly OPEN = 1;
  static last?: FakeSocket;
  readyState = 0;
  onopen?: () => void;
  constructor() {
    FakeSocket.last = this;
  }
  send() {}
  close() {}
}

afterEach(() => vi.unstubAllGlobals());

test('the source line comes back when the chart reconnects', async () => {
  vi.stubGlobal('WebSocket', FakeSocket);
  let calls = 0;
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      calls++;
      if (calls === 1) {
        return new Response('{"type":"about:blank","title":"Bad Gateway","status":502}', {
          status: 502,
          headers: { 'Content-Type': 'application/problem+json' },
        });
      }
      const sources = {
        items: [
          {
            slug: 'binance',
            name: 'Binance',
            termsURL: 'https://www.binance.com/en/terms',
            freshness: 'realtime',
          },
        ],
      };
      return new Response(JSON.stringify(sources), {
        headers: { 'Content-Type': 'application/json' },
      });
    }),
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <LiveChart instrument="binance:BTCUSDT" tf="1m" />
      <SourceAttribution instrument="binance:BTCUSDT" />
    </QueryClientProvider>,
  );
  // As when the server was down: the sources request has failed.
  await vi.waitFor(() => expect(client.getQueryState(['/api/v1/sources'])?.status).toBe('error'));
  expect(screen.queryByText(/Data from Binance/)).toBeNull();

  act(() => {
    const ws = FakeSocket.last as FakeSocket;
    ws.readyState = FakeSocket.OPEN;
    ws.onopen?.();
  });
  expect(await screen.findByText(/Data from Binance/)).toBeDefined();
  expect(calls).toBe(2);
});
