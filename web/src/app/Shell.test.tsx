// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, expect, test, vi } from 'vitest';
import { Shell } from './Shell';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ to, children }: { to: string; children: ReactNode }) => <a href={to}>{children}</a>,
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderShell(session: unknown) {
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async () =>
        new Response(JSON.stringify(session), { headers: { 'Content-Type': 'application/json' } }),
    ),
  );
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Shell>
        <p>content</p>
      </Shell>
    </QueryClientProvider>,
  );
}

test('Shell shows the app name and renders its content in the main landmark', () => {
  renderShell({ mode: 'personal', setupRequired: false });

  expect(screen.getByRole('heading', { level: 1, name: 'Wickframe' })).toBeDefined();
  expect(screen.getByRole('main').textContent).toBe('content');
  expect(screen.getByRole('link', { name: 'Data sources' }).getAttribute('href')).toBe(
    '/settings/sources',
  );
});

test('in server mode the header has the signed-in user, their links and sign-out', async () => {
  renderShell({
    mode: 'server',
    setupRequired: false,
    user: { id: 'u1', username: 'root', role: 'admin', version: 1, createdAt: '' },
  });

  expect(await screen.findByText('root')).toBeDefined();
  expect(screen.getByRole('link', { name: 'Users' }).getAttribute('href')).toBe('/settings/users');
  expect(screen.getByRole('link', { name: 'Password' }).getAttribute('href')).toBe(
    '/settings/password',
  );
  expect(screen.getByRole('button', { name: 'Sign out' })).toBeDefined();
});
