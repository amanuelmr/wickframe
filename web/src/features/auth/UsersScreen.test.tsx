// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { UsersScreen } from './UsersScreen';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

let requests: { method: string; url: string; body: unknown; ifMatch: string | null }[];
let answer: (method: string, url: string) => Response | undefined;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': status < 400 ? 'application/json' : 'application/problem+json' },
  });

const ann = { id: 'u2', username: 'ann', role: 'member', version: 4, createdAt: '' };

function renderScreen() {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <UsersScreen />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  requests = [];
  answer = () => undefined;
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      requests.push({
        method,
        url,
        body: init?.body && JSON.parse(String(init.body)),
        ifMatch: new Headers(init?.headers).get('If-Match'),
      });
      return answer(method, url) ?? json({ items: [ann] });
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test('a member is told only an admin manages users, without the form', async () => {
  answer = () =>
    json(
      {
        type: 'urn:wickframe:problem:forbidden',
        title: 'Forbidden',
        status: 403,
        detail: 'only an admin may do this',
      },
      403,
    );
  renderScreen();
  expect((await screen.findByRole('alert')).textContent).toBe('only an admin may do this');
  expect(screen.queryByRole('button', { name: 'Add' })).toBeNull();
});

test('changing a role sends the version it was made to', async () => {
  renderScreen();
  fireEvent.change(await screen.findByLabelText('Role of ann'), { target: { value: 'admin' } });
  await waitFor(() =>
    expect(requests.find((r) => r.method === 'PATCH')).toEqual({
      method: 'PATCH',
      url: '/api/v1/users/u2',
      body: { role: 'admin' },
      ifMatch: '"4"',
    }),
  );
});

test('the last admin keeping their role is explained', async () => {
  renderScreen();
  answer = (method) =>
    method === 'PATCH'
      ? json(
          {
            type: 'urn:wickframe:problem:conflict',
            title: 'Conflict',
            status: 409,
            detail: 'the last admin cannot become a member',
          },
          409,
        )
      : undefined;
  fireEvent.change(await screen.findByLabelText('Role of ann'), { target: { value: 'admin' } });
  expect((await screen.findByRole('alert')).textContent).toBe(
    'the last admin cannot become a member',
  );
});

test('adding a user sends their username, password and role, and names a field the server refused', async () => {
  renderScreen();
  answer = (method) =>
    method === 'POST'
      ? json(
          {
            type: 'urn:wickframe:problem:validation-error',
            title: 'Unprocessable Entity',
            status: 422,
            detail: 'validation failed',
            errors: [{ location: 'body.password', message: 'must be 12 to 128 characters' }],
          },
          422,
        )
      : undefined;
  fireEvent.change(await screen.findByLabelText('Username'), { target: { value: 'bob' } });
  fireEvent.change(screen.getByLabelText('Password, 12 to 128 characters'), {
    target: { value: 'a long password' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Add' }));

  expect((await screen.findByRole('alert')).textContent).toBe('must be 12 to 128 characters');
  expect(requests.find((r) => r.method === 'POST')?.body).toEqual({
    username: 'bob',
    password: 'a long password',
    role: 'member',
  });
});
