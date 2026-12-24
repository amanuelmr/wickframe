// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, expect, test, vi } from 'vitest';
import { AuditScreen } from './AuditScreen';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const entry = (id: string, action: string) => ({
  id,
  at: '2026-12-25T09:00:00Z',
  action,
  target: 'user:u1',
  ip: '198.51.100.1',
  userAgent: 'test',
  outcome: 'success',
  detail: { role: 'admin' },
});

test('the log pages back to older entries', async () => {
  const urls: string[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      urls.push(url);
      const body = url.includes('pageToken')
        ? { items: [entry('e2', 'sign_in')] }
        : { items: [entry('e1', 'role_change')], nextPageToken: 'tok' };
      return new Response(JSON.stringify(body), {
        headers: { 'Content-Type': 'application/json' },
      });
    }),
  );
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AuditScreen />
    </QueryClientProvider>,
  );
  expect(await screen.findByText('role change')).toBeDefined();
  expect(screen.getByText('role: admin')).toBeDefined();
  fireEvent.click(screen.getByRole('button', { name: 'Older' }));
  expect(await screen.findByText('sign in')).toBeDefined();
  await waitFor(() => expect(urls.at(-1)).toBe('/api/v1/audit?pageSize=50&pageToken=tok'));
  expect(screen.queryByRole('button', { name: 'Older' })).toBeNull();
});
