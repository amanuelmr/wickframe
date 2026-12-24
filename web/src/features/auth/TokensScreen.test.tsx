// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { TokensScreen } from './TokensScreen';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

let requests: { method: string; url: string; body: unknown }[];
let role: string;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const ci = { id: 't1', name: 'CI', scopes: ['read'], createdAt: '2026-12-24T00:00:00Z' };

beforeEach(() => {
  requests = [];
  role = 'member';
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      requests.push({ method, url, body: init?.body && JSON.parse(String(init.body)) });
      if (url === '/api/v1/session')
        return json({
          mode: 'server',
          setupRequired: false,
          user: { id: 'u1', username: 'ann', role, version: 1, createdAt: '' },
        });
      if (method === 'POST')
        return json({ token: { ...ci, id: 't2', name: 'laptop' }, secret: 'wf_secret' }, 201);
      if (method === 'DELETE') return new Response(null, { status: 204 });
      return json({ items: [ci] });
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderScreen() {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <TokensScreen />
    </QueryClientProvider>,
  );
}

test('a new token is shown once, with the scopes and expiry chosen', async () => {
  renderScreen();
  fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'laptop' } });
  fireEvent.click(screen.getByLabelText('Write'));
  fireEvent.change(screen.getByLabelText('Expires on (UTC; empty for never)'), {
    target: { value: '2027-01-31' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Make' }));

  expect((await screen.findByRole('status')).textContent).toContain('wf_secret');
  expect(requests.find((r) => r.method === 'POST')?.body).toEqual({
    name: 'laptop',
    scopes: ['read', 'write'],
    expiresAt: '2027-01-31T00:00:00.000Z',
  });
});

test('only an admin is offered the admin scope', async () => {
  renderScreen();
  expect(await screen.findByLabelText('Alerts')).toBeDefined();
  expect(screen.queryByLabelText('Admin')).toBeNull();
  cleanup();
  role = 'admin';
  renderScreen();
  expect(await screen.findByLabelText('Admin')).toBeDefined();
});

test('revoking a token deletes it', async () => {
  renderScreen();
  fireEvent.click(await screen.findByRole('button', { name: 'Revoke CI' }));
  await waitFor(() =>
    expect(requests.find((r) => r.method === 'DELETE')?.url).toBe('/api/v1/tokens/t1'),
  );
});
