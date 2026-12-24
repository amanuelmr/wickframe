// SPDX-License-Identifier: AGPL-3.0-only

import type { Page } from '@playwright/test';
import { expect, firstPaintMark, mark, percentile, report, test } from './fixtures';

// docs/perf.md gives the method and the numbers. A 4x CPU throttle stands in for
// the reference client, a mid-range 2022 laptop, and its budgets are asserted
// locally; CI runs unthrottled only, as throttling its runners models no real
// machine.
const ci = !!process.env.CI;
const throttles = ci ? [1] : [1, 4];

/** Opens a new page, with the CPU slowed down rate times. */
async function openPage(page: Page, rate: number): Promise<Page> {
  const p = await page.context().newPage();
  if (rate > 1) {
    const cdp = await p.context().newCDPSession(p);
    await cdp.send('Emulation.setCPUThrottlingRate', { rate });
  }
  return p;
}

/** Adds indicators to the default layout through the indicator picker and waits for it to save. */
async function addIndicators(page: Page, ids: string[]) {
  await page.goto('/');
  await mark(page, firstPaintMark);
  for (const id of ids)
    await page.getByRole('combobox', { name: 'Add indicator' }).selectOption(id);
  await expect(page.getByRole('button', { name: /^Remove / })).toHaveCount(ids.length);
  await expect(page.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible();
}

test.describe('NFR-PERF-01', () => {
  test.use({ bars: 5000 });
  const runs = 10;

  for (const rate of throttles) {
    test(`first candle paint with 5,000 stored bars and 3 indicators, CPU ${rate}x`, async ({
      page,
    }) => {
      await addIndicators(page, ['sma', 'ema', 'rsi']);
      const took: number[] = [];
      for (let i = 0; i < runs; i++) {
        const p = await openPage(page, rate);
        await p.goto('/');
        took.push((await mark(p, firstPaintMark)).since);
        await p.close();
      }
      const p95 = percentile(took, 95);
      report(
        'NFR-PERF-01',
        `CPU ${rate}x: navigation to first candle paint over ${runs} loads: p50 ${Math.round(percentile(took, 50))} ms, p95 ${Math.round(p95)} ms`,
      );
      expect(p95).toBeLessThanOrEqual(1000);
    });
  }
});

test.describe('NFR-PERF-02', () => {
  // The chart keeps at most 20,000 bars, the forming one among them.
  test.use({ bars: 21_000 });
  const loadedBars = 19_999;

  for (const rate of throttles) {
    test(`pan and zoom with 20,000 bars and 5 indicators, CPU ${rate}x`, async ({ page }) => {
      test.setTimeout(180_000);
      await addIndicators(page, ['sma', 'ema', 'bbands', 'rsi', 'macd']);
      const p = await openPage(page, rate);
      let loaded = 0;
      let inFlight = 0;
      p.on('request', (r) => {
        if (r.url().includes('/api/v1/')) inFlight++;
      });
      p.on('requestfinished', async (r) => {
        if (r.url().includes('/api/v1/candles')) {
          const body = (await (await r.response())?.json()) as { bars: unknown[] };
          loaded += body.bars.length;
        }
        if (r.url().includes('/api/v1/')) inFlight--;
      });
      await p.goto('/');
      await mark(p, firstPaintMark);
      const chart = p.locator('canvas').first();
      const box = await chart.boundingBox();
      if (!box) throw new Error('no chart canvas');
      const x = box.x + box.width / 2;
      const y = box.y + box.height / 2;
      await p.mouse.move(x, y);
      // Zoomed out, each drag back shows older bars, which the chart then loads.
      for (let i = 0; i < 20; i++) await p.mouse.wheel(0, 500);
      await expect
        .poll(
          async () => {
            await p.mouse.move(x - box.width / 3, y);
            await p.mouse.down();
            await p.mouse.move(x + box.width / 3, y, { steps: 5 });
            await p.mouse.up();
            return loaded;
          },
          { timeout: 120_000, intervals: [100] },
        )
        .toBeGreaterThanOrEqual(loadedBars);
      await expect.poll(() => inFlight, { timeout: 30_000 }).toBe(0);

      await p.evaluate(() => {
        const w = globalThis as unknown as { frames: number[]; recording: boolean };
        w.frames = [];
        w.recording = true;
        const tick = (t: number) => {
          w.frames.push(t);
          if (w.recording) requestAnimationFrame(tick);
        };
        requestAnimationFrame(tick);
      });
      const until = Date.now() + 5000;
      for (let i = 0; Date.now() < until; i++) {
        await p.mouse.move(x, y);
        await p.mouse.down();
        await p.mouse.move(x + (i % 2 ? 200 : -200), y, { steps: 10 });
        await p.mouse.up();
        await p.mouse.wheel(0, i % 2 ? 300 : -300);
      }
      const frames = await p.evaluate(() => {
        const w = globalThis as unknown as { frames: number[]; recording: boolean };
        w.recording = false;
        return w.frames;
      });
      const gaps = frames.slice(1).map((t, i) => t - (frames[i] as number));
      const fps = (1000 * gaps.length) / ((frames.at(-1) as number) - (frames[0] as number));
      report(
        'NFR-PERF-02',
        `CPU ${rate}x: ${loaded} bars loaded, ${gaps.length} frames: ${fps.toFixed(1)} fps, p95 frame ${percentile(gaps, 95).toFixed(1)} ms`,
      );
      // CI's GPU-less runners measured 54–57 fps, too close to 55 to assert on shared machines.
      expect(fps).toBeGreaterThanOrEqual(ci ? 45 : 55);
    });
  }
});
