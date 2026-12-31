// SPDX-License-Identifier: AGPL-3.0-only

import { execFileSync, spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { once } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { createInterface } from 'node:readline';

export const root = path.resolve(import.meta.dirname, '../..');
export const binary = path.join(
  root,
  'bin',
  process.platform === 'win32' ? 'wickframe.exe' : 'wickframe',
);
export const seedbars = path.join(root, 'bin', 'seedbars');

/** A wickframe server on a fresh data directory. */
export type Server = {
  origin: string;
  /** In server mode, the token that makes the first admin. */
  setupToken?: string | undefined;
  /** When the process was started, in Unix ms. */
  startedAt: number;
  log: string[];
  stop(): Promise<void>;
};

/**
 * Starts the binary with no configuration file and only the offline fake
 * source, on a free loopback port, with bars of fake:DEMO stored first, and
 * returns once it is ready.
 */
export async function startServer(
  bars: number,
  mode: 'personal' | 'server' = 'personal',
): Promise<Server> {
  const dataDir = mkdtempSync(path.join(tmpdir(), 'wickframe-e2e-'));
  if (bars > 0) execFileSync(seedbars, ['--data-dir', dataDir, '--bars', String(bars)]);
  const startedAt = Date.now();
  const proc = spawn(
    binary,
    ['serve', '--sources', 'fake', '--data-dir', dataDir, '--addr', '127.0.0.1:0'],
    {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: {
        ...process.env,
        WICKFRAME_MODE: mode,
        WICKFRAME_SECURITY_SECRET_KEY: randomBytes(32).toString('base64'),
      },
    },
  );
  const exited = once(proc, 'exit');
  const log: string[] = [];
  const origin = await new Promise<string>((resolve, reject) => {
    proc.on('exit', (code) =>
      reject(new Error(`wickframe exited with ${code}:\n${log.join('\n')}`)),
    );
    for (const stream of [proc.stdout, proc.stderr]) {
      createInterface({ input: stream }).on('line', (line) => {
        log.push(line);
        // net/http logs some errors as plain text.
        if (!line.startsWith('{')) return;
        const entry = JSON.parse(line) as { msg?: string; url?: string };
        if (entry.msg === 'serving' && entry.url) resolve(entry.url);
      });
    }
  });
  // Ready once the first catalogue sync has ended; polling, not a timing.
  for (;;) {
    const res = await fetch(`${origin}/readyz`).catch(() => undefined);
    if (res?.ok) break;
    await new Promise((r) => setTimeout(r, 20));
  }
  const setupToken = log.join('\n').match(/setup token ([A-Za-z0-9_-]+)/)?.[1];
  return {
    origin,
    setupToken,
    startedAt,
    log,
    stop: async () => {
      proc.kill('SIGTERM');
      await exited;
      rmSync(dataDir, { recursive: true, force: true });
    },
  };
}
