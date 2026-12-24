// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen } from '@testing-library/react';
import type { ReactNode } from 'react';
import { expect, test, vi } from 'vitest';
import { Shell } from './Shell';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ to, children }: { to: string; children: ReactNode }) => <a href={to}>{children}</a>,
}));

test('Shell shows the app name and renders its content in the main landmark', () => {
  render(
    <Shell>
      <p>content</p>
    </Shell>,
  );

  expect(screen.getByRole('heading', { level: 1, name: 'Wickframe' })).toBeDefined();
  expect(screen.getByRole('main').textContent).toBe('content');
  expect(screen.getByRole('link', { name: 'Data sources' }).getAttribute('href')).toBe(
    '/settings/sources',
  );
});
