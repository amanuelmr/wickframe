// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { AlertForm } from './AlertForm';
import { AlertsScreen } from './AlertsScreen';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

let requests: { method: string; url: string; body: unknown }[];

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const rsi = {
  id: 'rsi',
  name: 'Relative Strength Index',
  shortName: 'RSI',
  category: 'momentum',
  pane: 'separate',
  levels: [30, 70],
  params: [{ id: 'length', schema: { default: 14 } }],
  outputs: [{ id: 'rsi', kind: 'line' }],
};

const alert = {
  id: 'a1',
  name: 'RSI over 70',
  instrument: 'fake:DEMO',
  tf: '1m',
  policy: 'once_per_bar_close',
  status: 'active',
  version: 1,
  createdAt: '',
  updatedAt: '',
  condition: {
    op: 'crosses_above',
    a: { kind: 'indicator', indicator: 'rsi', params: { length: 14 }, output: 'rsi' },
    b: { kind: 'value', value: 70 },
  },
};

const delivery = {
  id: 'd1',
  alert: 'a1',
  alertName: 'RSI over 70',
  event: 'e1',
  channel: 'c1',
  channelName: 'Phone',
  kind: 'ntfy',
  status: 'failed',
  attempts: 1,
  lastError: 'the receiver answered 404',
  createdAt: '1970-01-01T00:03:00Z',
  updatedAt: '1970-01-01T00:03:01Z',
};

beforeEach(() => {
  requests = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      requests.push({ method, url, body: init?.body && JSON.parse(String(init.body)) });
      if (url.startsWith('/api/v1/indicators')) return json({ indicators: [rsi] });
      if (url.startsWith('/api/v1/notification-channels'))
        return json({ items: [{ id: 'c1', name: 'Phone', kind: 'ntfy', secrets: [] }] });
      if (url.startsWith('/api/v1/notification-deliveries/d1:retry'))
        return new Response(null, { status: 204 });
      if (url.startsWith('/api/v1/notification-deliveries/d1'))
        return json({
          ...delivery,
          history: [
            { at: '1970-01-01T00:03:01Z', durationMs: 12, result: 'failed', httpStatus: 404 },
          ],
        });
      if (url.startsWith('/api/v1/notification-deliveries')) return json({ items: [delivery] });
      if (url.includes('/events'))
        return json({
          items: [
            {
              id: 'e1',
              barT: 120_000,
              firedAt: '1970-01-01T00:03:00Z',
              late: true,
              values: { a: 71.5, b: 70, upper: null, ref: null },
            },
          ],
        });
      if (method === 'POST')
        return json({ ...alert, status: 'paused' }, url.endsWith('alerts') ? 201 : 200);
      return json({ items: [alert] });
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const wrap = (node: ReactNode) =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      {node}
    </QueryClientProvider>,
  );

test('an alert on an indicator of the chart sends that output against the value', async () => {
  const onDone = vi.fn();
  wrap(
    <AlertForm
      symbol="fake:DEMO"
      tf="1m"
      indicators={[{ id: 'rsi', params: { length: 14 } }]}
      onDone={onDone}
    />,
  );
  await screen.findAllByRole('option', { name: 'RSI 14' });
  fireEvent.change(screen.getByLabelText('When'), { target: { value: '1' } });
  expect((screen.getByLabelText('When') as HTMLSelectElement).selectedOptions[0]?.textContent).toBe(
    'RSI 14',
  );
  fireEvent.change(screen.getByLabelText('Value'), { target: { value: '70' } });
  fireEvent.click(screen.getByRole('button', { name: 'Create alert' }));
  await waitFor(() => expect(onDone).toHaveBeenCalled());
  expect(requests.find((r) => r.method === 'POST')?.body).toEqual({
    name: 'fake:DEMO 1m',
    instrument: 'fake:DEMO',
    tf: '1m',
    policy: 'once_per_bar_close',
    condition: {
      op: 'crosses_above',
      a: { kind: 'indicator', indicator: 'rsi', params: { length: 14 }, output: 'rsi' },
      b: { kind: 'value', value: 70 },
    },
  });
});

test('a move is on the price, by a percentage within a number of bars, re-arming as chosen', async () => {
  wrap(<AlertForm symbol="fake:DEMO" tf="5m" indicators={[]} onDone={() => undefined} />);
  fireEvent.change(await screen.findByLabelText('Condition'), {
    target: { value: 'moves_up_pct' },
  });
  expect(screen.queryByLabelText('When')).toBeNull();
  fireEvent.change(screen.getByLabelText('Percent'), { target: { value: '2.5' } });
  fireEvent.change(screen.getByLabelText('Within bars'), { target: { value: '12' } });
  fireEvent.change(screen.getByLabelText('Fires'), { target: { value: 'every_time' } });
  fireEvent.change(screen.getByLabelText('Re-arm after seconds'), { target: { value: '300' } });
  fireEvent.click(screen.getByRole('button', { name: 'Create alert' }));
  await waitFor(() => expect(requests.some((r) => r.method === 'POST')).toBe(true));
  expect(requests.find((r) => r.method === 'POST')?.body).toMatchObject({
    tf: '5m',
    policy: 'every_time',
    rearmSeconds: 300,
    condition: { op: 'moves_up_pct', a: { kind: 'price' }, percent: 2.5, bars: 12 },
  });
});

test('an alert on a rectangle saves it, then follows it on entering or exiting', async () => {
  const save = vi.fn(async () => {});
  const onDone = vi.fn();
  wrap(
    <AlertForm
      symbol="fake:DEMO"
      tf="1m"
      indicators={[]}
      onDone={onDone}
      drawing={{ layout: 'l1', id: 'd1', tool: 'rectangle', save }}
    />,
  );
  const ops = within(await screen.findByLabelText('Condition')).getAllByRole('option');
  expect(ops.map((o) => o.textContent)).toEqual(['enters the rectangle', 'exits the rectangle']);
  expect(screen.queryByLabelText('Lower')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Create alert' }));
  await waitFor(() => expect(onDone).toHaveBeenCalled());
  expect(save).toHaveBeenCalled();
  expect(requests.find((r) => r.method === 'POST')?.body).toMatchObject({
    name: 'fake:DEMO 1m the rectangle',
    condition: { op: 'enters_channel', a: { kind: 'price' }, drawing: { layout: 'l1', id: 'd1' } },
  });
});

test('the list reads each condition, pauses an alert and shows its late firings', async () => {
  wrap(<AlertsScreen />);
  expect(await screen.findByText('RSI 14 crosses above 70')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: 'Pause RSI over 70' }));
  await waitFor(() =>
    expect(requests.some((r) => r.method === 'POST' && r.url === '/api/v1/alerts/a1:pause')).toBe(
      true,
    ),
  );
  fireEvent.click(screen.getByRole('button', { name: 'History of RSI over 70' }));
  const row = (await screen.findByText('1970-01-01 00:02 UTC')).closest('tr') as HTMLElement;
  expect(within(row).getByText('71.5')).toBeTruthy();
  expect(within(row).getByText('Late')).toBeTruthy();
});

test('an alert names the channels it also notifies, with its message', async () => {
  const onDone = vi.fn();
  wrap(<AlertForm symbol="fake:DEMO" tf="1m" indicators={[]} onDone={onDone} />);
  fireEvent.click(await screen.findByRole('checkbox', { name: /Phone/ }));
  fireEvent.change(screen.getByLabelText(/^Message/), { target: { value: '{{.Alert.Name}}' } });
  fireEvent.change(screen.getByLabelText('Value'), { target: { value: '1' } });
  fireEvent.click(screen.getByRole('button', { name: 'Create alert' }));
  await waitFor(() => expect(onDone).toHaveBeenCalled());
  expect(requests.find((r) => r.method === 'POST')?.body).toMatchObject({
    channels: ['c1'],
    message: '{{.Alert.Name}}',
  });
});

test("an alert's history lists its failed delivery, with its attempts, to retry", async () => {
  wrap(<AlertsScreen />);
  fireEvent.click(await screen.findByRole('button', { name: 'History of RSI over 70' }));
  const row = (await screen.findByText('the receiver answered 404')).closest('tr') as HTMLElement;
  expect(within(row).getByText('Failed')).toBeTruthy();
  fireEvent.click(within(row).getByRole('button', { name: 'Attempts to Phone' }));
  expect(await screen.findByText(/failed for good, HTTP 404/)).toBeTruthy();
  fireEvent.click(within(row).getByRole('button', { name: 'Retry to Phone' }));
  await waitFor(() =>
    expect(
      requests.some(
        (r) => r.method === 'POST' && r.url === '/api/v1/notification-deliveries/d1:retry',
      ),
    ).toBe(true),
  );
  expect(requests.some((r) => r.url.startsWith('/api/v1/notification-deliveries?alert=a1'))).toBe(
    true,
  );
});
