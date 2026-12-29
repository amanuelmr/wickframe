// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { SecurityScreen } from './SecurityScreen';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));

let requests: { method: string; url: string; body: unknown }[];
let security: Record<string, unknown>;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const soon = () => new Date(Date.now() + 60_000).toISOString();

beforeEach(() => {
  requests = [];
  security = { totp: false, recoveryCodesLeft: 0, passkeys: [], identities: [] };
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      requests.push({ method, url, body: init?.body && JSON.parse(String(init.body)) });
      if (url === '/api/v1/session')
        return json({
          mode: 'server',
          setupRequired: false,
          user: { id: 'u1', username: 'ann', role: 'member', version: 1, createdAt: '' },
          signIn: { oidc: 'Acme', passkeys: true },
        });
      if (url === '/api/v1/session/security') return json(security);
      if (url === '/api/v1/session/reauth') {
        security = { ...security, recentUntil: soon() };
        return new Response(null, { status: 204 });
      }
      if (url === '/api/v1/session/totp/setup')
        return json({
          secret: 'JBSWY3DPEHPK3PXP',
          uri: 'otpauth://totp/Wickframe:ann?secret=JBSWY3DPEHPK3PXP',
        });
      if (url === '/api/v1/session/totp') {
        security = { ...security, totp: true, recoveryCodesLeft: 2 };
        return json({ codes: ['aaaa-bbbb-cccc-dddd', 'eeee-ffff-gggg-hhhh'] });
      }
      return new Response(null, { status: 204 });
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
      <SecurityScreen />
    </QueryClientProvider>,
  );
}

test('changes need the user to confirm it is them first', async () => {
  renderScreen();
  const setUp = await screen.findByRole('button', { name: 'Set up an authenticator app' });
  expect(setUp.hasAttribute('disabled')).toBe(true);
  expect(screen.queryByRole('link', { name: 'Link your Acme account' })).toBeNull();

  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'my password' } });
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));

  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Set up an authenticator app' }).hasAttribute('disabled'),
    ).toBe(false),
  );
  expect(requests.find((r) => r.url === '/api/v1/session/reauth')?.body).toEqual({
    password: 'my password',
  });
  expect(screen.getByRole('link', { name: 'Link your Acme account' }).getAttribute('href')).toBe(
    '/api/v1/session/oidc/start?link=true',
  );
});

test('setting up an authenticator app shows its key, then the recovery codes once', async () => {
  security = { ...security, recentUntil: soon() };
  renderScreen();
  fireEvent.click(await screen.findByRole('button', { name: 'Set up an authenticator app' }));
  expect(await screen.findByText('JBSWY3DPEHPK3PXP')).toBeDefined();
  fireEvent.change(screen.getByLabelText('Code'), { target: { value: '123456' } });
  fireEvent.click(screen.getByRole('button', { name: 'Turn on' }));

  expect(await screen.findByText('aaaa-bbbb-cccc-dddd')).toBeDefined();
  expect(requests.find((r) => r.url === '/api/v1/session/totp')?.body).toEqual({ code: '123456' });
  expect(await screen.findByText(/2 recovery codes left/)).toBeDefined();
});

test('passkeys are listed and removed', async () => {
  security = {
    ...security,
    recentUntil: soon(),
    passkeys: [{ id: 'p1', name: 'laptop', createdAt: '2026-12-24T00:00:00Z' }],
  };
  renderScreen();
  expect(await screen.findByText('laptop')).toBeDefined();
  expect(screen.getByText('never used')).toBeDefined();
  fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
  await waitFor(() =>
    expect(
      requests.some((r) => r.method === 'DELETE' && r.url === '/api/v1/session/passkeys/p1'),
    ).toBe(true),
  );
});
