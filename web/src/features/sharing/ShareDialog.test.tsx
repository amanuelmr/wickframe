// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { ShareDialog } from './ShareDialog';

let requests: { method: string; url: string; body?: unknown }[];
let shares: { userId: string; username: string; access: string; createdAt: string }[];

beforeEach(() => {
  requests = [];
  shares = [{ userId: 'u-bob', username: 'bob', access: 'read', createdAt: '' }];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      requests.push({ method, url, ...(body && { body }) });
      const json = (b: unknown, status = 200) =>
        new Response(JSON.stringify(b), {
          status,
          headers: {
            'Content-Type': status < 400 ? 'application/json' : 'application/problem+json',
          },
        });
      if (method === 'GET') return json({ items: shares });
      if (method === 'DELETE') return new Response(null, { status: 204 });
      if (body.username === 'nobody')
        return json(
          {
            title: 'Unprocessable Entity',
            status: 422,
            errors: [{ location: 'body.username', message: 'is no active user' }],
          },
          422,
        );
      return json({ userId: 'u-x', createdAt: '', ...body });
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderDialog() {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ShareDialog kind="layout" id="l1" name="Majors" onClose={() => {}} />
    </QueryClientProvider>,
  );
}

test('shares with a user, changes what they may do, and stops sharing', async () => {
  renderDialog();
  expect(await screen.findByText('bob')).toBeDefined();
  fireEvent.change(screen.getByLabelText('Username'), { target: { value: 'cy' } });
  fireEvent.change(screen.getByLabelText('What they may do'), { target: { value: 'edit' } });
  fireEvent.click(screen.getByRole('button', { name: 'Share' }));
  await waitFor(() =>
    expect(requests.find((r) => r.method === 'POST')).toEqual({
      method: 'POST',
      url: '/api/v1/layouts/l1/shares',
      body: { username: 'cy', access: 'edit' },
    }),
  );
  fireEvent.change(screen.getByLabelText('What bob may do'), { target: { value: 'edit' } });
  await waitFor(() =>
    expect(requests.filter((r) => r.method === 'POST').at(-1)?.body).toEqual({
      username: 'bob',
      access: 'edit',
    }),
  );
  fireEvent.click(screen.getByRole('button', { name: 'Stop sharing with bob' }));
  await waitFor(() =>
    expect(
      requests.some((r) => r.method === 'DELETE' && r.url === '/api/v1/layouts/l1/shares/u-bob'),
    ).toBe(true),
  );
});

test('says when there is no such user', async () => {
  renderDialog();
  fireEvent.change(await screen.findByLabelText('Username'), { target: { value: 'nobody' } });
  fireEvent.click(screen.getByRole('button', { name: 'Share' }));
  expect((await screen.findByRole('alert')).textContent).toBe('Username is no active user');
});
