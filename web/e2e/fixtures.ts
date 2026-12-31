// SPDX-License-Identifier: AGPL-3.0-only

import { test as base, expect, type Page } from '@playwright/test';
import { type Server, startServer } from './server';

/** The marks the chart engine sets (web/src/chart/engine/candle-chart.ts). */
export const firstPaintMark = 'wickframe:first-paint';
export const liveMark = 'wickframe:live';

type Fixtures = {
  /** How many 1m bars of fake:DEMO the server's store holds when it starts. */
  bars: number;
  /** The server's mode: personal, or server, which requires sign-in. */
  mode: 'personal' | 'server';
  server: Server;
};

export const test = base.extend<Fixtures>({
  bars: [0, { option: true }],
  mode: ['personal', { option: true }],
  server: async ({ bars, mode }, use, testInfo) => {
    const server = await startServer(bars, mode);
    await use(server);
    await server.stop();
    if (testInfo.status !== testInfo.expectedStatus) {
      await testInfo.attach('server.log', {
        body: server.log.join('\n'),
        contentType: 'text/plain',
      });
    }
  },
  baseURL: async ({ server }, use) => use(server.origin),
  // Only the server may be reached, over HTTP or WebSocket, and nothing may break its Content
  // Security Policy: anything else fails the test.
  context: async ({ context, server }, use) => {
    const host = new URL(server.origin).host;
    const elsewhere: string[] = [];
    const violations: string[] = [];
    context.on('console', (m) => {
      if (m.text().includes('Content Security Policy')) violations.push(m.text());
    });
    await context.route('**/*', (route) => {
      const url = new URL(route.request().url());
      if (url.host === host) return route.continue();
      elsewhere.push(url.href);
      return route.abort('blockedbyclient');
    });
    await context.routeWebSocket(/.*/, (ws) => {
      if (new URL(ws.url()).host === host) return ws.connectToServer();
      elsewhere.push(ws.url());
      return ws.close();
    });
    await use(context);
    expect(elsewhere, 'requests to hosts other than the server').toEqual([]);
    expect(violations, 'Content Security Policy violations').toEqual([]);
  },
});

export { expect };

/** Waits for a performance mark and returns when it was set, since navigation and in Unix ms. */
export async function mark(page: Page, name: string): Promise<{ since: number; at: number }> {
  await page.waitForFunction((n) => performance.getEntriesByName(n, 'mark').length > 0, name);
  return page.evaluate((n) => {
    const m = performance.getEntriesByName(n, 'mark')[0] as PerformanceMark;
    return { since: m.startTime, at: performance.timeOrigin + m.startTime };
  }, name);
}

/** Reports a measured number in the test's annotations and on the console. */
export function report(type: string, description: string) {
  test.info().annotations.push({ type, description });
  console.log(`${type}: ${description}`);
}

/** The p-th percentile of values, by nearest rank. */
export function percentile(values: number[], p: number): number {
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil((p / 100) * sorted.length) - 1)] ?? Number.NaN;
}
