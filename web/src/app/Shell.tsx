// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router';
import type { ReactNode } from 'react';
import { AccountLinks } from '../features/auth';
import { Logo } from '../ui/Logo';

export function Shell({ children }: { children: ReactNode }) {
  return (
    <>
      <header className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3">
        <h1>
          <Logo className="h-5 w-auto" />
        </h1>
        <nav aria-label="Settings" className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <Link to="/alerts" className="text-sm underline">
            Alerts
          </Link>
          <Link to="/settings/notifications" className="text-sm underline">
            Notifications
          </Link>
          <Link to="/settings/sources" className="text-sm underline">
            Data sources
          </Link>
          <Link to="/settings/data" className="text-sm underline">
            Export and import
          </Link>
          <AccountLinks />
        </nav>
      </header>
      <main className="p-4">{children}</main>
    </>
  );
}
