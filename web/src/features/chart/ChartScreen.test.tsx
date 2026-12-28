// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, expect, test, vi } from 'vitest';
import { getListSourcesQueryKey } from '../../api/generated/wickframe';
import { ChartNotice } from './ChartNotice';
import { ChartScreen } from './ChartScreen';
import { SourceAttribution } from './SourceAttribution';
import { SymbolSearch } from './SymbolSearch';
import { paneFromSearch, parseChartSearch, searchFromPane } from './search';

// The chart itself has tests of its own, and needs a socket.
vi.mock('./LiveChart', () => ({ LiveChart: () => <div>chart</div> }));
vi.mock('../watchlists/WatchlistPanel', () => ({
  WatchlistPanel: () => <aside aria-label="Watchlist" />,
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

/** Answers API requests with fixed JSON bodies by path. */
function stubAPI(bodies: Record<string, unknown>) {
  const fetch = vi.fn(async (url: string) => {
    const path = url.split('?')[0] ?? url;
    return new Response(JSON.stringify(bodies[path]), {
      headers: { 'Content-Type': 'application/json' },
    });
  });
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

function withQueries(ui: ReactNode) {
  return render(<QueryClientProvider client={new QueryClient()}>{ui}</QueryClientProvider>);
}

test('chart search params fall back to the demo market in 1m', () => {
  expect(parseChartSearch({})).toEqual({ symbol: 'fake:DEMO', tf: '1m' });
  expect(parseChartSearch({ symbol: 'binance:BTCUSDT', tf: '4h' })).toEqual({
    symbol: 'binance:BTCUSDT',
    tf: '4h',
  });
  expect(parseChartSearch({ symbol: 'BTCUSDT', tf: '7m', indicators: 'rsi' })).toEqual({
    symbol: 'fake:DEMO',
    tf: '1m',
  });
  // An empty list is left out of the URL.
  expect(parseChartSearch({ indicators: [] })).toEqual({ symbol: 'fake:DEMO', tf: '1m' });
});

test('chart search params keep a chart type and hidden volume, leaving the defaults out', () => {
  expect(parseChartSearch({ type: 'area', volume: false })).toEqual({
    symbol: 'fake:DEMO',
    tf: '1m',
    type: 'area',
    volume: false,
  });
  expect(parseChartSearch({ type: 'candles', volume: true })).toEqual({
    symbol: 'fake:DEMO',
    tf: '1m',
  });
  expect(parseChartSearch({ type: 'pie', volume: 'no' })).toEqual({
    symbol: 'fake:DEMO',
    tf: '1m',
  });
});

test('the toolbar switches the chart type and volume, keeping the rest of the chart', () => {
  stubAPI({});
  const onChange = vi.fn();
  const rsi = [{ id: 'rsi', params: { length: 14 } }];
  withQueries(
    <ChartScreen
      layout="l1"
      menu={null}
      symbol="binance:BTCUSDT"
      tf="1h"
      indicators={rsi}
      onChange={onChange}
    />,
  );
  expect(screen.getByRole('radio', { name: 'Candles' })).toHaveProperty('checked', true);

  fireEvent.click(screen.getByRole('radio', { name: 'Area' }));
  expect(onChange).toHaveBeenLastCalledWith({
    symbol: 'binance:BTCUSDT',
    tf: '1h',
    indicators: rsi,
    type: 'area',
  });
  fireEvent.click(screen.getByRole('checkbox', { name: 'Volume' }));
  expect(onChange).toHaveBeenLastCalledWith({
    symbol: 'binance:BTCUSDT',
    tf: '1h',
    indicators: rsi,
    volume: false,
  });
});

test('W and the toolbar button open and close the watchlist, which stays as left', () => {
  stubAPI({});
  localStorage.clear();
  const screenFor = () =>
    withQueries(
      <ChartScreen layout="l1" menu={null} symbol="fake:DEMO" tf="1m" onChange={vi.fn()} />,
    );
  screenFor();
  const shown = () => screen.queryByRole('complementary', { name: 'Watchlist' }) !== null;
  expect(shown()).toBe(false);
  fireEvent.keyDown(document.body, { key: 'w' });
  expect(shown()).toBe(true);
  cleanup();
  screenFor();
  expect(shown()).toBe(true);
  fireEvent.click(screen.getByRole('button', { name: 'Watchlist' }));
  expect(shown()).toBe(false);

  // Not with a modifier, while typing, or while a drawing tool is being placed.
  fireEvent.keyDown(document.body, { key: 'w', ctrlKey: true });
  fireEvent.keyDown(document.body, { key: 'W', shiftKey: true });
  fireEvent.keyDown(screen.getByLabelText('Search symbols'), { key: 'w' });
  const tools = document.createElement('div');
  tools.setAttribute('aria-label', 'Drawing tools');
  tools.innerHTML = '<button aria-pressed="true">Trend line</button>';
  document.body.append(tools);
  fireEvent.keyDown(document.body, { key: 'w' });
  tools.remove();
  expect(shown()).toBe(false);
});

test('an instrument whose source is not configured is not charted, and says so', async () => {
  stubAPI({ '/api/v1/sources': { items: [{ slug: 'binance', name: 'Binance' }] } });
  withQueries(
    <ChartScreen layout="l1" menu={null} symbol="kraken:XBTUSD" tf="1h" onChange={vi.fn()} />,
  );
  expect(await screen.findByText(/The source “kraken” is not configured/)).toBeTruthy();
  expect(screen.queryByText('chart')).toBeNull();
  expect(screen.getByRole('searchbox', { name: 'Search symbols' })).toBeTruthy();
  cleanup();
  withQueries(
    <ChartScreen layout="l1" menu={null} symbol="binance:BTCUSDT" tf="1h" onChange={vi.fn()} />,
  );
  await waitFor(() => expect(screen.getByText('chart')).toBeTruthy());
  expect(screen.queryByText(/is not configured/)).toBeNull();
  cleanup();
  // Imported instruments have no source to configure.
  const client = new QueryClient();
  client.setQueryData(getListSourcesQueryKey(), { items: [{ slug: 'binance', name: 'Binance' }] });
  render(
    <QueryClientProvider client={client}>
      <ChartScreen layout="l1" menu={null} symbol="csv:EURUSD" tf="1h" onChange={vi.fn()} />
    </QueryClientProvider>,
  );
  expect(screen.getByText('chart')).toBeTruthy();
  expect(screen.queryByText(/is not configured/)).toBeNull();
});

test('chart search params keep the indicators, dropping malformed and repeated ones', () => {
  const rsi = { id: 'rsi', params: { length: 14, source: 'close' } };
  const search = parseChartSearch({
    indicators: [rsi, { params: {} }, { id: 'sma' }, { ...rsi }, 'ema'],
  });
  expect(search.indicators).toEqual([rsi, { id: 'sma', params: {} }]);
  const many = Array.from({ length: 12 }, (_, i) => ({ id: 'sma', params: { length: i + 1 } }));
  expect(parseChartSearch({ indicators: many }).indicators).toHaveLength(10);
});

test('chart search params keep each pane’s scale, linear left out, and carry them to the layout and back', () => {
  const search = parseChartSearch({
    symbol: 'binance:BTCUSDT',
    scale: 'log',
    indicators: [
      { id: 'rsi', params: {}, scale: 'percent' },
      { id: 'macd', params: {}, scale: 'linear' },
      { id: 'atr', params: {}, scale: 'logarithmic' },
    ],
  });
  expect(search.scale).toBe('log');
  expect(search.indicators).toEqual([
    { id: 'rsi', params: {}, scale: 'percent' },
    { id: 'macd', params: {} },
    { id: 'atr', params: {} },
  ]);
  expect(parseChartSearch({ scale: 'linear' }).scale).toBeUndefined();
  const pane = paneFromSearch(search, undefined);
  expect(pane.scale).toBe('log');
  expect(searchFromPane(pane)).toEqual(search);
  expect(paneFromSearch(parseChartSearch({}), undefined)).not.toHaveProperty('scale');
});

test('the price scale is picked in the toolbar, linear leaving it out of the search', () => {
  stubAPI({ '/api/v1/sources': { items: [{ slug: 'binance', name: 'Binance' }] } });
  const onChange = vi.fn();
  const search = { symbol: 'binance:BTCUSDT', tf: '1h' as const, scale: 'log' as const };
  withQueries(<ChartScreen layout="l1" menu={null} {...search} onChange={onChange} />);
  expect(
    (screen.getByRole('radio', { name: 'Logarithmic scale' }) as HTMLInputElement).checked,
  ).toBe(true);
  fireEvent.click(screen.getByRole('radio', { name: 'Percentage scale' }));
  expect(onChange).toHaveBeenLastCalledWith({ ...search, scale: 'percent' });
  fireEvent.click(screen.getByRole('radio', { name: 'Linear scale' }));
  expect(onChange).toHaveBeenLastCalledWith({ symbol: 'binance:BTCUSDT', tf: '1h' });
});

test('prices are adjusted per chart, raw leaving it out, and the layout keeps it (FR-DATA-12)', () => {
  stubAPI({ '/api/v1/sources': { items: [{ slug: 'alpaca', name: 'Alpaca' }] } });
  const onChange = vi.fn();
  const search = { symbol: 'alpaca:AAPL', tf: '1D' as const };
  withQueries(<ChartScreen layout="l1" menu={null} {...search} onChange={onChange} />);
  const select = screen.getByRole('combobox', { name: 'Price adjustment' });
  fireEvent.change(select, { target: { value: 'split_div' } });
  expect(onChange).toHaveBeenLastCalledWith({ ...search, adjust: 'split_div' });
  fireEvent.change(select, { target: { value: 'raw' } });
  expect(onChange).toHaveBeenLastCalledWith(search);

  const adjusted = parseChartSearch({ ...search, adjust: 'split' });
  expect(searchFromPane(paneFromSearch(adjusted, undefined))).toEqual(adjusted);
  expect(parseChartSearch({ ...search, adjust: 'raw' })).not.toHaveProperty('adjust');
});

test('symbol search queries the catalogue and selects a result by key', async () => {
  const fetch = stubAPI({
    '/api/v1/instruments': {
      items: [
        { key: 'binance:BTCUSDT', display: 'BTC/USDT', status: 'active' },
        { key: 'binance:BTCUP', display: 'BTCUP/USDT', status: 'delisted' },
      ],
    },
  });
  const onSelect = vi.fn();
  withQueries(<SymbolSearch onSelect={onSelect} />);

  fireEvent.change(screen.getByLabelText('Search symbols'), { target: { value: ' btc ' } });
  const btc = await screen.findByRole('button', { name: /BTC\/USDT\s*binance:BTCUSDT$/ });
  expect(screen.getByRole('button', { name: /binance:BTCUP · delisted/ })).toBeDefined();
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(fetch.mock.calls[0]?.[0]).toBe('/api/v1/instruments?query=btc&pageSize=20');

  fireEvent.click(btc);
  expect(onSelect).toHaveBeenCalledWith('binance:BTCUSDT');
  await waitFor(() => expect(screen.queryByLabelText('Matching instruments')).toBeNull());
});

test("source attribution names the instrument's source and links its terms", async () => {
  stubAPI({
    '/api/v1/sources': {
      items: [
        {
          slug: 'binance',
          name: 'Binance',
          termsURL: 'https://www.binance.com/en/terms',
          freshness: 'delayed(15m0s)',
          status: { state: 'connecting', retryAt: '2026-12-24T09:31:05Z' },
        },
        {
          slug: 'stocks',
          name: 'Alpaca',
          termsURL: 'https://s3.amazonaws.com/files.alpaca.markets/terms.pdf',
          freshness: 'realtime',
          coverage: 'IEX only',
          status: { state: 'connected' },
        },
      ],
    },
  });
  withQueries(
    <>
      <SourceAttribution instrument="binance:BTCUSDT" />
      <SourceAttribution instrument="stocks:AAPL" />
    </>,
  );
  const [link] = await screen.findAllByRole('link', { name: 'Terms of use' });
  expect(link?.getAttribute('href')).toBe('https://www.binance.com/en/terms');
  expect(link?.getAttribute('rel')).toBe('noopener noreferrer');
  expect(
    screen.getByText(/^Data from Binance · Connecting, retrying at 09:31:05 UTC · Delayed 15m ·/),
  ).toBeDefined();
  expect(screen.getByText(/^Data from Alpaca · Connected · Real-time, IEX only ·/)).toBeDefined();
});

test('a chart notice shows the refusal, or a retry button when the server cannot be reached', () => {
  const onRetry = vi.fn();
  const { rerender } = render(
    <ChartNotice
      notice={{ kind: 'error', message: 'unknown instrument fake:NOPE' }}
      onRetry={onRetry}
    />,
  );
  expect(screen.getByRole('alert').textContent).toBe('unknown instrument fake:NOPE');
  expect(screen.queryByRole('button')).toBeNull();

  rerender(<ChartNotice notice={{ kind: 'unreachable' }} onRetry={onRetry} />);
  expect(screen.getByText('Cannot connect to the server.')).toBeDefined();
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(onRetry).toHaveBeenCalledOnce();
});
