// SPDX-License-Identifier: AGPL-3.0-only

import type { ReactNode } from 'react';
import { Logo } from '../ui/Logo';

export function Shell({ children }: { children: ReactNode }) {
  return (
    <>
      <header className="border-b px-4 py-3">
        <h1>
          <Logo className="h-5 w-auto" />
        </h1>
      </header>
      <main className="p-4">{children}</main>
    </>
  );
}
