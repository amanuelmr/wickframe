// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { Gate } from './Gate';

let session: unknown;
let requests: { method: string; url: string; body: unknown }[];
let answer: (url: string) => Response | undefined;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': status < 400 ? 'application/json' : 'application/problem+json' },
  });

beforeEach(() => {
  requests = [];
  answer = () => undefined;
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      requests.push({
        method: init?.method ?? 'GET',
        url,
        body: init?.body && JSON.parse(String(init.body)),
      });
      return answer(url) ?? json(session);
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderGate() {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <Gate>
        <p>the app</p>
      </Gate>
    </QueryClientProvider>,
  );
}

const root = { id: 'u1', username: 'root', role: 'admin', version: 1, createdAt: '' };

test('personal mode, which has no accounts, goes straight to the app', async () => {
  session = { mode: 'personal', setupRequired: false };
  renderGate();
  expect(await screen.findByText('the app')).toBeDefined();
});

test('signed in, server mode shows the app', async () => {
  session = { mode: 'server', setupRequired: false, user: root };
  renderGate();
  expect(await screen.findByText('the app')).toBeDefined();
});

test('signed out, server mode asks to sign in and then shows the app', async () => {
  session = { mode: 'server', setupRequired: false };
  answer = (url) =>
    url === '/api/v1/session' && requests.at(-1)?.method === 'POST' ? json(root) : undefined;
  renderGate();
  fireEvent.change(await screen.findByLabelText('Username'), { target: { value: 'root' } });
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'a password' } });
  session = { mode: 'server', setupRequired: false, user: root };
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));

  expect(await screen.findByText('the app')).toBeDefined();
  expect(requests.find((r) => r.method === 'POST')).toEqual({
    method: 'POST',
    url: '/api/v1/session',
    body: { username: 'root', password: 'a password' },
  });
});

test('a failed sign-in says why and stays on the form', async () => {
  session = { mode: 'server', setupRequired: false };
  answer = (url) =>
    url === '/api/v1/session' && requests.at(-1)?.method === 'POST'
      ? json(
          {
            type: 'urn:wickframe:problem:unauthorized',
            title: 'Unauthorized',
            status: 401,
            detail: 'wrong username or password',
          },
          401,
        )
      : undefined;
  renderGate();
  fireEvent.change(await screen.findByLabelText('Username'), { target: { value: 'root' } });
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'nope' } });
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));

  expect((await screen.findByRole('alert')).textContent).toBe('wrong username or password');
  expect(screen.queryByText('the app')).toBeNull();
});

test('with no admin yet, server mode asks for the setup token and the first admin', async () => {
  session = { mode: 'server', setupRequired: true };
  answer = (url) => (url === '/api/v1/setup' ? json(root) : undefined);
  renderGate();
  fireEvent.change(await screen.findByLabelText('Setup token'), { target: { value: 'tok' } });
  fireEvent.change(screen.getByLabelText('Admin username'), { target: { value: 'root' } });
  fireEvent.change(screen.getByLabelText('Password, 12 to 128 characters'), {
    target: { value: 'twelve chars!' },
  });
  session = { mode: 'server', setupRequired: false, user: root };
  fireEvent.click(screen.getByRole('button', { name: 'Make the admin' }));

  expect(await screen.findByText('the app')).toBeDefined();
  expect(requests.find((r) => r.url === '/api/v1/setup')?.body).toEqual({
    token: 'tok',
    username: 'root',
    password: 'twelve chars!',
  });
});
