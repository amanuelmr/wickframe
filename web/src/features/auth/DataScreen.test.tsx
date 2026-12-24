// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, expect, test, vi } from 'vitest';
import { DataScreen } from './DataScreen';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test('importing a file posts its archive and says what was added', async () => {
  const posted: unknown[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (_url: string, init?: RequestInit) => {
      posted.push(JSON.parse(String(init?.body)));
      return new Response(JSON.stringify({ layouts: 2, watchlists: 1 }), {
        headers: { 'Content-Type': 'application/json' },
      });
    }),
  );
  render(
    <QueryClientProvider client={new QueryClient()}>
      <DataScreen />
    </QueryClientProvider>,
  );
  const archive = {
    format: 'wickframe-export',
    version: 1,
    layouts: [],
    watchlists: [],
    alerts: [],
    settings: {},
  };
  fireEvent.change(screen.getByLabelText('Import an export'), {
    target: {
      files: [new File([JSON.stringify(archive)], 'export.json', { type: 'application/json' })],
    },
  });
  expect((await screen.findByRole('alert')).textContent).toBe(
    'Imported 2 layouts and 1 watchlists.',
  );
  await waitFor(() => expect(posted).toEqual([archive]));
});

test('a file that is not JSON is refused before sending', async () => {
  const fetch = vi.fn();
  vi.stubGlobal('fetch', fetch);
  render(
    <QueryClientProvider client={new QueryClient()}>
      <DataScreen />
    </QueryClientProvider>,
  );
  fireEvent.change(screen.getByLabelText('Import an export'), {
    target: { files: [new File(['not json'], 'x.json')] },
  });
  expect((await screen.findByRole('alert')).textContent).toBe('The file is not a Wickframe export');
  expect(fetch).not.toHaveBeenCalled();
});
