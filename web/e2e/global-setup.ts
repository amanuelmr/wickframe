// SPDX-License-Identifier: AGPL-3.0-only

import { execFileSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { binary, root, seedbars } from './server';

export default function globalSetup() {
  if (!existsSync(binary)) throw new Error(`${binary} is missing: run make build first`);
  execFileSync('go', ['build', '-o', seedbars, './internal/e2e/seedbars'], {
    cwd: root,
    stdio: 'inherit',
  });
}
