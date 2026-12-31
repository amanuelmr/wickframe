// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, describe, expect, test, vi } from 'vitest';
import type { Bar, IndicatorLines, IndicatorPoint } from '../../chart/engine/candle-chart';
import type { ChartIndicator } from '../indicators';
import { LiveChart } from './LiveChart';
import { SourceAttribution } from './SourceAttribution';

// What the chart shows, and whether its view is near the oldest bar.
const chart = vi.hoisted(() => ({
  bars: [] as Bar[],
  points: [] as IndicatorPoint[],
  near: false,
  tickSize: undefined as number | undefined,
  type: 'candles',
  stale: false,
  made: 0,
  viewChanged: () => {},
  view: null as { from: number; to: number } | null,
  lines: [] as IndicatorLines[],
  // Each pane's scale as last set: the price pane's under ''.
  scales: {} as Record<string, string>,
}));

// The chart engine draws on a canvas, which jsdom lacks, so this one keeps what it
// would draw with the same merges.
vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

vi.mock('../../chart/engine/candle-chart', async () => {
  const { prependOlder, replaceFrom } = await import('../../chart/model/bars');
  return {
    createCandleChart: (_: HTMLElement, lines: IndicatorLines[]) => {
      chart.made++;
      chart.lines = lines;
      chart.bars = [];
      chart.points = [];
      chart.near = false;
      return {
        setData: (page: Bar[]) => {
          chart.bars = replaceFrom(chart.bars, page);
        },
        setIndicator: (_: string, page: IndicatorPoint[]) => {
          chart.points = replaceFrom(chart.points, page);
        },
        update: (bar: Bar) => {
          chart.bars = replaceFrom(chart.bars, [bar]);
        },
        updateIndicator() {},
        prepend: (bars: Bar[], points: Record<string, IndicatorPoint[]>) => {
          chart.bars = prependOlder(chart.bars, bars);
          chart.points = prependOlder(chart.points, Object.values(points)[0] ?? []);
        },
        setTickSize: (tick: number) => {
          chart.tickSize = tick;
        },
        setType: (type: string) => {
          chart.type = type;
        },
        setVolume() {},
        setScale: (mode: string, key?: string) => {
          chart.scales[key ?? ''] = mode;
        },
        setStale: (stale: boolean) => {
          chart.stale = stale;
        },
        onReadout() {},
        onCrosshair() {},
        setCrosshair() {},
        clear: () => {
          chart.bars = [];
          chart.points = [];
        },
        bars: () => chart.bars,
        timeToX: () => null,
        xToTime: () => null,
        priceToY: () => null,
        yToPrice: () => null,
        paneSize: () => ({ width: 0, height: 0 }),
        addOverlay: () => () => {},
        redraw() {},
        setPanZoom() {},
        palette: () => ({ ink: '#000', series: [], background: '#fff', font: 'sans-serif' }),
        nearStart: () => chart.near,
        onViewChange: (f: () => void) => {
          chart.viewChanged = f;
        },
        view: () => chart.view,
        setView: (r: { from: number; to: number }) => {
          chart.view = r;
        },
        resetView: () => {
          chart.view = null;
        },
        indicatorPoints: () => chart.points,
        destroy() {},
      };
    },
  };
});

class FakeSocket {
  static readonly OPEN = 1;
  static last?: FakeSocket;
  static sent: { type: string; sub: string }[] = [];
  readyState = 0;
  onopen?: () => void;
  onmessage?: (e: { data: string }) => void;
  constructor() {
    FakeSocket.last = this;
  }
  send(data: string) {
    FakeSocket.sent.push(JSON.parse(data));
  }
  close() {}
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

test('the source line comes back when the chart reconnects', async () => {
  vi.stubGlobal('WebSocket', FakeSocket);
  let calls = 0;
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      if (!url.startsWith('/api/v1/sources')) return new Response('', { status: 404 });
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
            status: { state: 'connected' },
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
      <LiveChart layout="l1" instrument="binance:BTCUSDT" tf="1m" />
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

// Minute bars 0 to newest of a source whose history starts at bar 0.
const start = 1_800_000_000_000;
const time = (i: number) => start + i * 60_000;
const index = (t: number) => Math.floor((t - start) / 60_000);

function source() {
  const src = {
    newest: 5000,
    empty: false,
    fail: false,
    asked: [] as number[],
    // The corporate actions adjusted bars are adjusted for.
    actions: 'a',
    adjusts: new Set<string | null>(),
  };
  const page = (url: URL) => {
    const to = Number(url.searchParams.get('to'));
    const limit = Number(url.searchParams.get('limit'));
    const from = Number(url.searchParams.get('from') ?? start);
    const last = to === 0 ? src.newest : Math.min(index(to), src.newest);
    const first = Math.max(0, last - limit + 1, index(from));
    const times = src.empty
      ? []
      : Array.from({ length: last - first + 1 }, (_, i) => time(first + i));
    const adjust = url.searchParams.get('adjust');
    if (url.pathname === '/api/v1/candles' || url.pathname.endsWith('/series'))
      src.adjusts.add(adjust);
    return {
      times,
      nextTo: first > 0 ? time(first) - 1 : undefined,
      historyComplete: first === 0,
      ...(adjust !== 'raw' && { adjusted: src.actions }),
    };
  };
  const json = (body: unknown) =>
    new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string) => {
      const url = new URL(input, 'http://localhost');
      if (url.pathname.startsWith('/api/v1/instruments/')) return json({ tickSize: 0.5 });
      if (url.pathname === '/api/v1/sources') return json({ items: [] });
      if (url.pathname === '/api/v1/drawings') return json({ items: [] });
      if (url.pathname === '/api/v1/indicators')
        return json({
          indicators: [
            {
              id: 'sma',
              shortName: 'SMA',
              params: [],
              outputs: [{ id: 'sma' }],
              pane: 'overlay',
              levels: [],
            },
            {
              id: 'ichimoku',
              shortName: 'Ichimoku',
              params: [{ id: 'displacement', title: 'Displacement', schema: { default: 26 } }],
              outputs: [
                { id: 'base', kind: 'line' },
                { id: 'spanA', kind: 'line', shift: { param: 'displacement', sign: 1 } },
                { id: 'lagging', kind: 'line', shift: { param: 'displacement', sign: -1 } },
              ],
              pane: 'overlay',
              levels: [],
            },
          ],
        });
      if (url.pathname === '/api/v1/candles') src.asked.push(Number(url.searchParams.get('to')));
      if (src.fail) return new Response('', { status: 502 });
      const { times, ...rest } = page(url);
      if (url.pathname === '/api/v1/candles') {
        const bars = times.map((t) => ({ t, o: 1, h: 1, l: 1, c: 1, v: 1, rev: 0 }));
        return json({ bars, ...rest });
      }
      return json({ points: times.map((t) => ({ t, values: { sma: 1 } })), ...rest });
    }),
  );
  return src;
}

/** Answers the chart's newest subscribe as the server would. */
function server(message: object) {
  const ws = FakeSocket.last as FakeSocket;
  const sub = FakeSocket.sent.findLast((m) => m.type === 'subscribe')?.sub;
  ws.onmessage?.({ data: JSON.stringify({ sub, ...message }) });
}

const indexes = (items: { t: number }[]) => items.map((b) => index(b.t));
const range = (from: number, to: number) =>
  Array.from({ length: to - from + 1 }, (_, i) => from + i);

let client: QueryClient;
let rendered: ReturnType<typeof render> | undefined;

// The newest page, then one older page, as when the user has scrolled back once.
async function scrolledBack(props: Partial<Parameters<typeof LiveChart>[0]> = {}) {
  vi.stubGlobal('WebSocket', FakeSocket);
  const src = source();
  const before = FakeSocket.sent.length;
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  rendered = render(
    <QueryClientProvider client={client}>
      <LiveChart
        layout="l1"
        instrument="binance:BTCUSDT"
        tf="1m"
        indicators={[{ id: 'sma', params: {} }]}
        {...props}
      />
    </QueryClientProvider>,
  );
  await vi.waitFor(() => expect(FakeSocket.last).toBeDefined());
  const ws = FakeSocket.last as FakeSocket;
  if (ws.readyState !== FakeSocket.OPEN) {
    ws.readyState = FakeSocket.OPEN;
    ws.onopen?.();
  }
  await vi.waitFor(() =>
    expect(FakeSocket.sent.slice(before).some((m) => m.type === 'subscribe')).toBe(true),
  );
  server({ type: 'subscribed', lastClosedT: time(5000) });
  await vi.waitFor(() => expect(chart.bars).toHaveLength(2000));
  chart.near = true;
  chart.viewChanged();
  chart.near = false;
  await vi.waitFor(() => expect(indexes(chart.bars)).toEqual(range(1001, 5000)));
  return src;
}

test('adjusted bars come with adjusted indicators, and load anew when the actions change', async () => {
  const src = await scrolledBack({ adjust: 'split' });
  expect([...src.adjusts]).toEqual(['split']);
  expect(FakeSocket.sent.findLast((m) => m.type === 'subscribe')).toMatchObject({
    adjust: 'split',
  });
  const made = chart.made;

  // An older page adjusted for other actions cannot join the bars shown.
  src.actions = 'b';
  chart.near = true;
  chart.viewChanged();
  chart.near = false;
  await vi.waitFor(() => expect(chart.made).toBe(made + 1));
  server({ type: 'subscribed', lastClosedT: time(5000) });
  await vi.waitFor(() => expect(indexes(chart.bars)).toEqual(range(3001, 5000)));
});

test('switches the chart type without making the chart again or loading its bars', async () => {
  const src = await scrolledBack();
  const made = chart.made;
  const asked = src.asked.length;
  rendered?.rerender(
    <QueryClientProvider client={client}>
      <LiveChart
        layout="l1"
        instrument="binance:BTCUSDT"
        tf="1m"
        type="area"
        indicators={[{ id: 'sma', params: {} }]}
      />
    </QueryClientProvider>,
  );
  expect(chart.type).toBe('area');
  expect(chart.made).toBe(made);
  expect(src.asked).toHaveLength(asked);
  expect(indexes(chart.bars)).toEqual(range(1001, 5000));
});

test('scales each pane without making the chart again, and a new chart keeps the scales', async () => {
  const src = await scrolledBack();
  const made = chart.made;
  const asked = src.asked.length;
  const draw = (indicators: ChartIndicator[], scale?: 'log' | 'percent', tf: '1m' | '5m' = '1m') =>
    rendered?.rerender(
      <QueryClientProvider client={client}>
        <LiveChart
          layout="l1"
          instrument="binance:BTCUSDT"
          tf={tf}
          scale={scale}
          indicators={indicators}
        />
      </QueryClientProvider>,
    );
  draw([{ id: 'sma', params: {}, scale: 'percent' }], 'log');
  expect(chart.scales).toEqual({ '': 'log', sma: 'percent' });
  expect(chart.made).toBe(made);
  expect(src.asked).toHaveLength(asked);
  draw([{ id: 'sma', params: {} }]);
  expect(chart.scales).toEqual({ '': 'linear', sma: 'linear' });

  draw([{ id: 'sma', params: {}, scale: 'log' }], 'percent');
  chart.scales = {};
  // Another timeframe makes the chart again with the same scales.
  draw([{ id: 'sma', params: {}, scale: 'log' }], 'percent', '5m');
  await vi.waitFor(() => expect(chart.made).toBe(made + 1));
  expect(chart.scales).toEqual({ '': 'percent', sma: 'log' });
});

test('shows the range it is given once the bars load, and reports where a pan settles', async () => {
  chart.view = null;
  const onView = vi.fn();
  const onLoaded = vi.fn();
  await scrolledBack({ range: { from: time(4000), to: time(4500) }, onView, onLoaded });
  expect(chart.view).toEqual({ from: time(4000), to: time(4500) });
  expect(onLoaded).toHaveBeenCalledOnce();
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  const pan = (view: { from: number; to: number }) => {
    chart.view = view;
    chart.viewChanged();
  };
  pan({ from: time(4100), to: time(4600) });
  vi.advanceTimersByTime(1_000);
  pan({ from: time(4200), to: time(4700) });
  vi.advanceTimersByTime(1_999);
  expect(onView).not.toHaveBeenCalled();
  vi.advanceTimersByTime(1);
  expect(onView).toHaveBeenCalledExactlyOnceWith({ from: time(4200), to: time(4700) });
  // At the newest bar the chart follows new bars, so no range is kept.
  pan({ from: time(4600), to: time(5003) });
  vi.advanceTimersByTime(2_000);
  expect(onView).toHaveBeenLastCalledWith(undefined);
  pan({ from: time(4500), to: time(5002) });
  vi.advanceTimersByTime(2_000);
  expect(onView).toHaveBeenCalledTimes(2);
});

test('reports where a pan settles when it was given no range', async () => {
  chart.view = null;
  const onView = vi.fn();
  await scrolledBack({ onView });
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  chart.view = { from: time(4600), to: time(5003) };
  chart.viewChanged();
  vi.advanceTimersByTime(2_000);
  expect(onView).not.toHaveBeenCalled();
  chart.view = { from: time(4200), to: time(4700) };
  chart.viewChanged();
  vi.advanceTimersByTime(2_000);
  expect(onView).toHaveBeenCalledExactlyOnceWith({ from: time(4200), to: time(4700) });
});

test('with Ichimoku, keeps no range for a view reaching past the newest bar into its spans', async () => {
  chart.view = null;
  const onView = vi.fn();
  await scrolledBack({
    onView,
    indicators: [
      { id: 'sma', params: {} },
      { id: 'ichimoku', params: {} },
    ],
  });
  expect(chart.lines[1]?.shifts).toEqual({ spanA: 25, lagging: -25 });
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  // The newest bar is 25 slots left of the right edge, where the spans end.
  chart.view = { from: time(4600), to: time(5025) };
  chart.viewChanged();
  vi.advanceTimersByTime(2_000);
  chart.view = { from: time(4200), to: time(4700) };
  chart.viewChanged();
  vi.advanceTimersByTime(2_000);
  chart.view = { from: time(4590), to: time(5015) };
  chart.viewChanged();
  vi.advanceTimersByTime(2_000);
  expect(onView.mock.calls).toEqual([[{ from: time(4200), to: time(4700) }], [undefined]]);
});

test('the view buttons pan, zoom and reset the chart, and its data table lists the indicators (WCAG 2.5.7, 1.1.1)', async () => {
  chart.view = null;
  await scrolledBack();
  chart.view = { from: time(4991), to: time(5000) };
  fireEvent.click(screen.getByRole('button', { name: 'Data table' }));
  const table = screen.getByRole('table', { name: /the bars in view/ });
  expect(within(table).getAllByRole('columnheader').at(-1)?.textContent).toBe('SMA');
  expect(within(table).getAllByRole('row')).toHaveLength(11);
  expect(within(table).getAllByRole('row')[1]?.lastChild?.textContent).toBe('1.0');

  const view = within(screen.getByRole('group', { name: 'View' }));
  fireEvent.click(view.getByRole('button', { name: 'Pan left' }));
  expect(chart.view).toEqual({ from: time(4991) - 54_000, to: time(5000) - 54_000 });
  fireEvent.click(view.getByRole('button', { name: 'Zoom in' }));
  expect(chart.view).toEqual({ from: time(5000) - 54_000 - 432_000, to: time(5000) - 54_000 });
  fireEvent.click(view.getByRole('button', { name: 'Reset view' }));
  expect(chart.view).toBeNull();
});

test("takes the price format from the instrument's tick size", async () => {
  await scrolledBack();
  expect(chart.tickSize).toBe(0.5);
});

test('says why its data may be old, dims the price line, and clears by itself', async () => {
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(time(5010)); // ten minutes after the newest bar
  await scrolledBack();
  const status = () => screen.queryByText(/ · last update /)?.textContent;
  await vi.waitFor(
    () => expect(status()).toMatch(/^No new data · last update \d\d:\d\d:\d\d UTC$/),
    {
      timeout: 3000,
    },
  );
  expect(chart.stale).toBe(true);

  act(() => server({ type: 'status', source: 'binance', state: 'disconnected' }));
  expect(status()).toMatch(/^Source reconnecting/);
  act(() => server({ type: 'status', source: 'binance', state: 'disabled' }));
  expect(status()).toMatch(/^Source disabled/);
  act(() => server({ type: 'status', source: 'binance', state: 'connected' }));
  act(() => {
    const t = time(5010);
    server({ type: 'candle', seq: 1, t, o: 1, h: 1, l: 1, c: 1, v: 1, state: 'forming', rev: 0 });
  });
  await vi.waitFor(() => expect(status()).toBeUndefined(), { timeout: 3000 });
  expect(chart.stale).toBe(false);
});

describe('a reload', () => {
  test('that reaches the bars shown keeps the older ones and where the next page ends', async () => {
    const src = await scrolledBack();
    src.newest = 5500;
    server({ type: 'backfilled' });
    await vi.waitFor(() => expect(indexes(chart.bars)).toEqual(range(1001, 5500)));
    expect(indexes(chart.points)).toEqual(range(1001, 5500));

    chart.near = true;
    chart.viewChanged();
    await vi.waitFor(() => expect(src.asked.at(-1)).toBe(time(1001) - 1));
  });

  test('after an outage longer than a page replaces the bars and pages back with no hole', async () => {
    const src = await scrolledBack();
    src.newest = 9000;
    server({ type: 'backfilled' });
    await vi.waitFor(() => expect(indexes(chart.bars)).toEqual(range(7001, 9000)));
    expect(indexes(chart.points)).toEqual(range(7001, 9000));

    chart.near = true;
    chart.viewChanged();
    await vi.waitFor(() => expect(indexes(chart.bars)).toEqual(range(0, 9000)));
    expect(indexes(chart.points)).toEqual(range(0, 9000));
    expect(src.asked.slice(-5)).toEqual([
      0,
      time(7001) - 1,
      time(5001) - 1,
      time(3001) - 1,
      time(1001) - 1,
    ]);
    // At the oldest bar the source has, the chart offers an import for older ones.
    expect((await screen.findByRole('status')).textContent).toBe(
      'No more history from this source · import a file for older bars',
    );
  });

  test('of an empty page keeps the bars shown', async () => {
    const src = await scrolledBack();
    src.empty = true;
    server({ type: 'backfilled' });
    await vi.waitFor(() => expect(src.asked.at(-1)).toBe(0));
    await act(() => Promise.resolve());
    expect(indexes(chart.bars)).toEqual(range(1001, 5000));
  });

  test('that fails lets the bars shown be paged back', async () => {
    const src = await scrolledBack();
    src.fail = true;
    server({ type: 'backfilled' });
    await vi.waitFor(() => expect(src.asked.at(-1)).toBe(0));
    src.fail = false;

    chart.near = true;
    chart.viewChanged();
    await vi.waitFor(() => expect(src.asked.at(-1)).toBe(time(1001) - 1));
  });
});
