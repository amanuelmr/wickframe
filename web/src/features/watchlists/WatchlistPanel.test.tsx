// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import type { SummaryOptions } from '../../realtime/candles';
import { summaries } from './summaries';
import { WatchlistPanel } from './WatchlistPanel';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: unknown }) => <a href="/watchlists">{children as string}</a>,
}));

const subscriptions: { opts: SummaryOptions; stopped: boolean; alongside: number }[] = [];
vi.mock('../../realtime/candles', async (original) => ({
  sourceState: (await original<typeof import('../../realtime/candles')>()).sourceState,
  sharedConnection: () => ({
    summarise: (opts: SummaryOptions) => {
      const sub = {
        opts,
        stopped: false,
        alongside: subscriptions.filter((s) => !s.stopped).length,
      };
      subscriptions.push(sub);
      return () => {
        sub.stopped = true;
      };
    },
  }),
}));

// Rows are on screen when the test says so.
const observed = new Map<Element, (entries: IntersectionObserverEntry[]) => void>();
const onScreen = (...labels: string[]) =>
  act(() => {
    for (const [el, cb] of observed) {
      const name = el.textContent ?? '';
      cb([{ target: el, isIntersecting: labels.some((l) => name.includes(l)) } as never]);
    }
  });

let watchlist: {
  id: string;
  name: string;
  version: number;
  access?: string;
  sections: { name: string; items: string[] }[];
};
let puts: { body: unknown; ifMatch: string | null }[];

beforeEach(() => {
  subscriptions.length = 0;
  observed.clear();
  puts = [];
  localStorage.clear();
  summaries.setState({ rows: {}, socket: 'connected' });
  watchlist = {
    id: 'w1',
    name: 'Main',
    version: 1,
    sections: [
      { name: '', items: ['binance:BTCUSDT', 'binance:ETHUSDT', 'kraken:XBT/USD'] },
      { name: 'Later', items: ['oanda:EUR_USD'] },
    ],
  };
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private readonly cb: (entries: IntersectionObserverEntry[]) => void) {}
      observe(el: Element) {
        observed.set(el, this.cb);
      }
      unobserve(el: Element) {
        observed.delete(el);
      }
      disconnect() {}
    },
  );
  vi.stubGlobal('requestAnimationFrame', (f: FrameRequestCallback) => {
    f(0);
    return 1;
  });
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const path = url.split('?')[0] ?? url;
      const json = (body: unknown, status = 200) =>
        new Response(JSON.stringify(body), {
          status,
          headers: {
            'Content-Type': status < 400 ? 'application/json' : 'application/problem+json',
          },
        });
      if (path === '/api/v1/watchlists/w1/items' && init?.method === 'PUT') {
        const ifMatch = new Headers(init.headers).get('If-Match');
        puts.push({ body: JSON.parse(String(init.body)), ifMatch });
        if (ifMatch !== `"${watchlist.version}"`)
          return json({ status: 412, title: 'Precondition Failed', watchlist }, 412);
        watchlist = {
          ...watchlist,
          ...JSON.parse(String(init.body)),
          version: watchlist.version + 1,
        };
        return json(watchlist);
      }
      if (path === '/api/v1/watchlists')
        return json({ items: [{ id: 'w1', name: 'Main', items: 4, version: 1 }] });
      if (path === '/api/v1/watchlists/w1') return json(watchlist);
      if (path === '/api/v1/sources')
        return json({
          items: ['binance', 'kraken'].map((slug) => ({ slug, name: slug, freshness: 'realtime' })),
        });
      if (path === '/api/v1/instruments')
        return json({ items: [{ key: 'kraken:ETH/USD', display: 'ETH/USD', status: 'active' }] });
      return json({ status: 404, title: 'Not Found' }, 404);
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const panel = async (onPick = vi.fn()) => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <WatchlistPanel symbol="binance:BTCUSDT" onPick={onPick} />
    </QueryClientProvider>,
  );
  await screen.findByRole('button', { name: /^BTCUSDT/ });
  return onPick;
};
/** The rows of a section as the nth save sent them. */
const saved = (n: number, section: number) =>
  (puts[n]?.body as typeof watchlist | undefined)?.sections[section]?.items;
const row = (symbol: string) =>
  screen.getByRole('button', { name: new RegExp(`^${symbol.replace('/', '\\/')}`) });

test('only the rows on screen are subscribed, and a new set is subscribed before the old one ends', async () => {
  await panel();
  onScreen('BTCUSDT', 'ETHUSDT');
  await waitFor(() => expect(subscriptions).toHaveLength(1));
  expect(subscriptions[0]?.opts.instruments).toEqual(['binance:BTCUSDT', 'binance:ETHUSDT']);

  onScreen('ETHUSDT', 'XBT/USD');
  await waitFor(() => expect(subscriptions).toHaveLength(2));
  expect(subscriptions[1]?.opts.instruments).toEqual(['binance:ETHUSDT', 'kraken:XBT/USD']);
  expect(subscriptions[1]?.alongside).toBe(1);
  expect(subscriptions.map((s) => s.stopped)).toEqual([true, false]);

  cleanup();
  expect(subscriptions[1]?.stopped).toBe(true);
});

test('a row of a source that is not configured says so and is never subscribed', async () => {
  await panel();
  expect(within(row('EUR_USD')).getByText('source not configured')).toBeTruthy();
  onScreen('BTCUSDT', 'EUR_USD');
  await waitFor(() => expect(subscriptions).toHaveLength(1));
  expect(subscriptions[0]?.opts.instruments).toEqual(['binance:BTCUSDT']);
});

test('a row shows the last price, then its change since the day opened; a stale one is muted with why', async () => {
  await panel();
  onScreen('BTCUSDT', 'ETHUSDT');
  await waitFor(() => expect(subscriptions).toHaveLength(1));
  const now = Date.now();
  act(() =>
    subscriptions[0]?.opts.onSummary([
      { instrument: 'binance:BTCUSDT', t: now - 60_000, c: 105, o: null },
    ]),
  );
  expect(row('BTCUSDT').textContent).toContain('105.00');
  expect(within(row('BTCUSDT')).getByTitle('Change since 00:00 UTC').textContent).toBe('—');

  act(() =>
    subscriptions[0]?.opts.onSummary([
      { instrument: 'binance:BTCUSDT', t: now - 60_000, c: 105, o: 100 },
      { instrument: 'binance:ETHUSDT', t: now - 10 * 60_000, c: 90, o: 100 },
    ]),
  );
  const change = within(row('BTCUSDT')).getByTitle('Change since 00:00 UTC');
  expect(change.textContent).toBe('+5.00 +5.00%');
  expect(change.className).toContain('text-up');
  expect(row('BTCUSDT').getAttribute('title')).toBeNull();
  expect(row('ETHUSDT').getAttribute('title')).toBe('No new data');
  // A stale row's change is muted, not coloured.
  const down = within(row('ETHUSDT')).getByTitle('Change since 00:00 UTC');
  expect(down.textContent).toBe('−10.00 −10.00%');
  expect(down.className).not.toContain('text-down');
  expect(row('ETHUSDT').className).toContain('text-muted-foreground');

  for (const [state, why] of [
    ['disabled', 'Source disabled'],
    ['paused', 'Source reconnecting'], // a state this client does not know
  ] as const) {
    act(() =>
      subscriptions[0]?.opts.onSummary([
        { instrument: 'binance:BTCUSDT', t: now - 60_000, c: 105, o: 100, state },
      ]),
    );
    expect(row('BTCUSDT').getAttribute('title')).toBe(why);
  }
});

test('a price from a stored bar is muted with its last trade until a live bar arrives', async () => {
  await panel();
  onScreen('BTCUSDT', 'ETHUSDT');
  await waitFor(() => expect(subscriptions).toHaveLength(1));
  const now = Date.now();
  const minute = now - (now % 60_000) - 60_000;
  const hhmm = new Date(minute).toISOString().slice(11, 16);
  act(() =>
    subscriptions[0]?.opts.onSummary([
      { instrument: 'binance:BTCUSDT', t: minute, c: 105, o: 100, seed: minute + 60_000 },
      {
        instrument: 'binance:ETHUSDT',
        t: minute - 3_600_000,
        c: 90,
        o: null,
        seed: minute + 60_000,
      },
    ]),
  );
  expect(row('BTCUSDT').getAttribute('title')).toBe(`Last trade at ${hhmm} UTC`);
  expect(row('BTCUSDT').className).toContain('text-muted-foreground');
  expect(row('BTCUSDT').textContent).toContain('105.00');
  // A coarser bar says only that its last trade came before it closed.
  const closed = new Date(minute + 60_000).toISOString().slice(11, 16);
  expect(row('ETHUSDT').getAttribute('title')).toBe(`Last trade before ${closed} UTC`);

  act(() =>
    subscriptions[0]?.opts.onSummary([{ instrument: 'binance:BTCUSDT', t: now, c: 106, o: 100 }]),
  );
  expect(row('BTCUSDT').getAttribute('title')).toBeNull();
  expect(row('BTCUSDT').className).not.toContain('text-muted-foreground');
});

test('Alt+Down moves a row, saves the list on its version and announces where it went', async () => {
  await panel();
  fireEvent.keyDown(row('ETHUSDT'), { key: 'ArrowDown', altKey: true });
  expect(screen.getByText('Moved binance:ETHUSDT to position 3 of 3 in the list')).toBeTruthy();
  await waitFor(() => expect(puts).toHaveLength(1));
  expect(puts[0]).toEqual({
    ifMatch: '"1"',
    body: {
      sections: [
        { name: '', items: ['binance:BTCUSDT', 'kraken:XBT/USD', 'binance:ETHUSDT'] },
        { name: 'Later', items: ['oanda:EUR_USD'] },
      ],
    },
  });
  // Past the end of a section it goes into the next one.
  fireEvent.keyDown(row('ETHUSDT'), { key: 'ArrowDown', altKey: true });
  await waitFor(() => expect(puts).toHaveLength(2));
  expect(puts[1]?.ifMatch).toBe('"2"');
  expect(saved(1, 1)).toEqual(['binance:ETHUSDT', 'oanda:EUR_USD']);
  expect(screen.getByText('Moved binance:ETHUSDT to position 1 of 2 in Later')).toBeTruthy();
  fireEvent.keyDown(row('ETHUSDT'), { key: 'ArrowDown' });
  expect(screen.getByText('Moved binance:ETHUSDT to position 1 of 2 in Later')).toBeTruthy();
});

test('a row dropped on another takes its place', async () => {
  await panel();
  const data = { setData: vi.fn(), effectAllowed: '' };
  fireEvent.dragStart(row('XBT/USD'), { dataTransfer: data });
  fireEvent.dragOver(row('BTCUSDT'), { dataTransfer: data });
  fireEvent.drop(row('BTCUSDT'), { dataTransfer: data });
  await waitFor(() => expect(puts).toHaveLength(1));
  expect(saved(0, 0)).toEqual(['kraken:XBT/USD', 'binance:BTCUSDT', 'binance:ETHUSDT']);
});

test('an instrument is added from the symbol search and removed with its button', async () => {
  await panel();
  fireEvent.change(screen.getByLabelText('Search symbols'), { target: { value: 'eth' } });
  fireEvent.click(await screen.findByRole('button', { name: /kraken:ETH\/USD/ }));
  await waitFor(() => expect(puts).toHaveLength(1));
  expect(saved(0, 0)?.at(-1)).toBe('kraken:ETH/USD');

  fireEvent.click(screen.getByRole('button', { name: 'Remove binance:BTCUSDT' }));
  await waitFor(() => expect(puts).toHaveLength(2));
  expect(saved(1, 0)).toEqual(['binance:ETHUSDT', 'kraken:XBT/USD', 'kraken:ETH/USD']);
  expect(screen.queryByRole('button', { name: 'Remove binance:BTCUSDT' })).toBeNull();
});

test('clicking a row picks its instrument', async () => {
  const onPick = await panel();
  fireEvent.click(row('XBT/USD'));
  expect(onPick).toHaveBeenCalledWith('kraken:XBT/USD');
});

test('a change made elsewhere is kept, and this one is applied on top of it', async () => {
  await panel();
  watchlist = {
    ...watchlist,
    version: 5,
    sections: [
      {
        name: '',
        items: ['binance:BTCUSDT', 'binance:ETHUSDT', 'kraken:XBT/USD', 'kraken:SOL/USD'],
      },
    ],
  };
  fireEvent.click(screen.getByRole('button', { name: 'Remove binance:ETHUSDT' }));
  await waitFor(() => expect(puts).toHaveLength(2));
  expect(puts[1]).toEqual({
    ifMatch: '"5"',
    body: {
      sections: [{ name: '', items: ['binance:BTCUSDT', 'kraken:XBT/USD', 'kraken:SOL/USD'] }],
    },
  });
  expect(await screen.findByRole('button', { name: /^SOL\/USD/ })).toBeTruthy();
  expect(screen.queryByRole('alert')).toBeNull();
});

test('a watchlist shared read only is not changed, and says why', async () => {
  watchlist = { ...watchlist, access: 'read' };
  await panel();
  fireEvent.keyDown(row('ETHUSDT'), { key: 'ArrowDown', altKey: true });
  expect(await screen.findByText('This watchlist is shared with you read only')).toBeTruthy();
  expect(screen.queryByText(/^Moved/)).toBeNull();
  expect(puts).toHaveLength(0);
});
