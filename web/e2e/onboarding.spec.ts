// SPDX-License-Identifier: AGPL-3.0-only

import { expect, liveMark, mark, percentile, report, test } from './fixtures';

// NFR-UX-01 on the offline fake source, as no test reaches an exchange. The
// real default, Binance with no flags, was checked live (docs/perf.md).
// Of the 5 minutes, the time the server and the browser take.
const ceilingMs = 5_000;

test('a new user gets a live chart with no configuration file', async ({ page, server }) => {
  const candles: number[] = [];
  await page.routeWebSocket(`${server.origin.replace(/^http/, 'ws')}/api/v1/ws`, (ws) => {
    const upstream = ws.connectToServer();
    upstream.onMessage((m) => {
      if (typeof m === 'string' && m.includes('"type":"candle"')) candles.push(Date.now());
      ws.send(m);
    });
  });

  await page.goto('/');
  const paint = await mark(page, 'wickframe:first-paint');
  const startToPaint = paint.at - server.startedAt;
  report('NFR-UX-01', `process start to first candle paint: ${Math.round(startToPaint)} ms`);
  expect(startToPaint).toBeLessThan(ceilingMs);

  await expect(page.getByText(/^Data from Fake market · Connected · Real-time/)).toBeVisible();
  await page.getByRole('button', { name: 'Watchlist' }).click();
  await expect(page.getByRole('complementary', { name: 'Watchlist' })).toContainText('DEMO/USD');

  // Live updates: each one drawn after its frame reached the page.
  const drawn: number[] = [];
  for (let i = 0; i < 5; i++) {
    await page.evaluate((n) => performance.clearMarks(n), liveMark);
    const live = await mark(page, liveMark);
    const arrived = candles.filter((t) => t <= live.at).at(-1);
    if (arrived !== undefined) drawn.push(live.at - arrived);
  }
  expect(drawn.length).toBeGreaterThan(0);
  report(
    'NFR-PERF-03 (browser)',
    `candle frame to drawn: p50 ${Math.round(percentile(drawn, 50))} ms over ${drawn.length} updates`,
  );
});
