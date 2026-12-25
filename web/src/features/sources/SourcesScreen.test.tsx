// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import type { Source } from '../../api/generated/wickframe';
import { SourcesScreen } from './SourcesScreen';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

const keyed = {
  id: 'keyed',
  name: 'Keyed',
  termsURL: 'https://example.org/keyed',
  freshness: 'delayed(15m0s)',
  settings: {
    type: 'object',
    properties: {
      region: { type: 'string', title: 'Region' },
      hours: { type: 'string', title: 'Hours', enum: ['regular', 'extended'] },
      apiKey: { type: 'string', title: 'API key', writeOnly: true },
    },
    required: ['apiKey'],
    additionalProperties: false,
  },
};

const mine: Source = {
  id: 's1',
  slug: 'keyed',
  connector: 'keyed',
  name: 'Mine',
  termsURL: 'https://example.org/keyed',
  freshness: 'delayed(15m0s)',
  enabled: true,
  coverage: 'IEX only',
  settings: { region: 'eu' },
  credentials: { apiKey: { configured: true, last4: '1234' } },
  status: { state: 'error', lastError: 'the credentials cannot be opened' },
  version: 3,
  createdAt: '2026-12-24T09:00:00Z',
  updatedAt: '2026-12-24T09:00:00Z',
};

let requests: { method: string; path: string; body: unknown; ifMatch: string | null }[];
let answers: Record<string, () => Response>;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': status < 400 ? 'application/json' : 'application/problem+json' },
  });

beforeEach(() => {
  requests = [];
  answers = {};
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      const path = url.split('?')[0] ?? url;
      if (method === 'GET' && path === '/api/v1/sources') return json({ items: [mine] });
      if (method === 'GET' && path === '/api/v1/connectors') return json({ items: [keyed] });
      requests.push({
        method,
        path: url,
        body: init?.body ? JSON.parse(String(init.body)) : undefined,
        ifMatch: new Headers(init?.headers).get('If-Match'),
      });
      return answers[`${method} ${url}`]?.() ?? json(mine);
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const screenWithSources = async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <SourcesScreen />
    </QueryClientProvider>,
  );
  return within(await screen.findByRole('row', { name: /Mine/ }));
};

test('a source shows its status, freshness and last error in words', async () => {
  const row = await screenWithSources();
  expect(row.getByText('Error')).toBeDefined();
  expect(row.getByText('Delayed 15m, IEX only')).toBeDefined();
  expect(row.getByText('the credentials cannot be opened')).toBeDefined();
});

test('the edit form is built from the schema, shows a configured secret and sends it only when typed', async () => {
  const row = await screenWithSources();
  fireEvent.click(row.getByRole('button', { name: 'Edit Mine' }));
  const form = within(screen.getByRole('form', { name: 'Mine settings' }));
  const key = form.getByLabelText('API key') as HTMLInputElement;
  expect(key.type).toBe('password');
  expect(key.placeholder).toBe('configured …1234');
  expect(key.required).toBe(false);
  expect((form.getByLabelText('Region') as HTMLInputElement).value).toBe('eu');
  expect((form.getByLabelText('Hours') as HTMLSelectElement).value).toBe('regular');

  fireEvent.click(form.getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0]).toEqual({
    method: 'PATCH',
    path: '/api/v1/sources/s1',
    body: { name: 'Mine', settings: { region: 'eu' }, credentials: {} },
    ifMatch: '"3"',
  });

  fireEvent.click((await screenWithSources()).getByRole('button', { name: 'Edit Mine' }));
  const again = within(
    screen.getAllByRole('form', { name: 'Mine settings' }).at(-1) as HTMLElement,
  );
  fireEvent.change(again.getByLabelText('API key'), { target: { value: 'new-key' } });
  fireEvent.change(again.getByLabelText('Hours'), { target: { value: 'extended' } });
  fireEvent.click(again.getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(requests).toHaveLength(2));
  expect(requests[1]?.body).toEqual({
    name: 'Mine',
    settings: { region: 'eu', hours: 'extended' },
    credentials: { apiKey: 'new-key' },
  });
});

test('a new source needs its required secret, and its slug is optional', async () => {
  await screenWithSources();
  fireEvent.change(screen.getByLabelText('Add a source'), { target: { value: 'keyed' } });
  const form = within(screen.getByRole('form', { name: 'New Keyed source' }));
  expect((form.getByLabelText('API key') as HTMLInputElement).required).toBe(true);
  expect((form.getByLabelText(/^Slug/) as HTMLInputElement).placeholder).toBe('keyed');
  fireEvent.change(form.getByLabelText('API key'), { target: { value: 'secret-1' } });
  fireEvent.click(form.getByRole('button', { name: 'Add' }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0]?.body).toEqual({
    connector: 'keyed',
    name: 'Keyed',
    settings: {},
    credentials: { apiKey: 'secret-1' },
    enabled: true,
  });
});

test('a test shows its result inline', async () => {
  answers['POST /api/v1/sources/s1:test'] = () =>
    json({ ok: true, instruments: 412, symbol: 'BTCUSD', candleT: Date.UTC(2026, 11, 24, 9, 30) });
  const row = await screenWithSources();
  fireEvent.click(row.getByRole('button', { name: 'Test Mine' }));
  const status = screen.getByRole('status');
  await waitFor(() =>
    expect(status.textContent).toBe(
      'Test passed: 412 instruments, a bar of BTCUSD at 09:30:00 UTC',
    ),
  );

  answers['POST /api/v1/sources/s1:test'] = () =>
    json(
      { status: 502, title: 'Bad Gateway', detail: 'instruments: 503 Service Unavailable' },
      502,
    );
  fireEvent.click(row.getByRole('button', { name: 'Test Mine' }));
  await waitFor(() =>
    expect(status.textContent).toBe('Test failed: instruments: 503 Service Unavailable'),
  );
});

test('the enabled toggle changes the stored version', async () => {
  const row = await screenWithSources();
  fireEvent.click(row.getByRole('checkbox', { name: 'Mine enabled' }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0]).toMatchObject({ method: 'PATCH', body: { enabled: false }, ifMatch: '"3"' });
});

test('delete asks first, and again with what uses a source in use', async () => {
  answers['DELETE /api/v1/sources/s1'] = () =>
    json(
      {
        status: 409,
        title: 'Conflict',
        detail: 'in use',
        errors: [
          { location: 'watchlists', message: 'uses the source', value: 'Crypto' },
          { location: 'layouts', message: 'uses the source', value: 'Main' },
        ],
      },
      409,
    );
  answers['DELETE /api/v1/sources/s1?force=true'] = () => new Response(null, { status: 204 });
  const row = await screenWithSources();
  fireEvent.click(row.getByRole('button', { name: 'Delete Mine' }));
  expect(requests).toHaveLength(0);
  expect(screen.getByText('Delete “Mine”? Its candles stay.')).toBeDefined();
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
  expect(
    await screen.findByText(
      'The watchlist “Crypto” and the layout “Main” use “Mine” and will show it as not configured. Delete it anyway?',
    ),
  ).toBeDefined();
  fireEvent.click(screen.getByRole('button', { name: 'Delete anyway' }));
  await waitFor(() =>
    expect(requests.map((r) => `${r.method} ${r.path}`)).toEqual([
      'DELETE /api/v1/sources/s1',
      'DELETE /api/v1/sources/s1?force=true',
    ]),
  );
});
