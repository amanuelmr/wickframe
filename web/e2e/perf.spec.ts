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

/**
 * Adds one drawing of each of eight tools to the layout shown, each from the oldest of the
 * bars the chart loads to the newest, so all are on screen wherever it is panned.
 */
async function addDrawings(page: Page, loaded: number) {
  const layout = new URL(page.url()).pathname.split('/').at(-1);
  type Bar = { t: number; h: number; l: number };
  const barsTo = async (to?: number): Promise<Bar[]> =>
    (
      await (
        await page.request.get('/api/v1/candles', {
          params: { instrument: 'fake:DEMO', tf: '1m', limit: 100, ...(to && { to }) },
        })
      ).json()
    ).bars;
  const newest = await barsTo();
  const last = newest.at(-1) as Bar;
  const oldest = await barsTo(last.t - (loaded - 100) * 60_000);
  const at = (bars: Bar[], i: number, high: boolean) => {
    const b = bars[i] as Bar;
    return { t: b.t, p: high ? b.h : b.l };
  };
  const old = (i: number, high = false) => at(oldest, i, high);
  const now = (i: number, high = false) => at(newest, i, high);
  const tools: [string, { t: number; p: number }[]][] = [
    ['trend_line', [old(0), now(99, true)]],
    ['rectangle', [old(10, true), now(90)]],
    ['fib_retracement', [old(20), now(80, true)]],
    ['parallel_channel', [old(30), now(70, true), now(70)]],
    ['fib_extension', [old(40), now(60, true), now(50)]],
    ['position', [old(50), now(40, true), { ...now(40), p: 2 * old(50).p - now(40, true).p }]],
    ['price_range', [old(60), now(30, true)]],
    ['date_range', [old(70, true), now(20)]],
  ];
  const res = await page.request.post('/api/v1/drawings:batchUpdate', {
    data: {
      layout,
      instrument: 'fake:DEMO',
      upserts: tools.map(([tool, anchors], z) => ({
        id: crypto.randomUUID(),
        tool,
        anchors,
        style: { color: 'ink', width: 2, dash: false },
        v: 1,
        z,
        locked: false,
        hidden: false,
        version: 0,
      })),
    },
  });
  expect(res.status()).toBe(200);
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

  for (const [rate, grid] of throttles.flatMap(
    (r) =>
      [
        [r, '1'],
        [r, '2x2'],
      ] as const,
  )) {
    const in2x2 = grid === '2x2' ? ' in a 2x2 grid' : '';
    test(`pan and zoom with 20,000 bars, 5 indicators and 8 drawings${in2x2}, CPU ${rate}x`, async ({
      page,
    }) => {
      test.setTimeout(180_000);
      await addIndicators(page, ['sma', 'ema', 'bbands', 'rsi', 'macd']);
      await addDrawings(page, loadedBars);
      // The other three charts copy the first, with its indicators, and stream alongside it.
      if (grid === '2x2') {
        await page.getByLabel('Grid').selectOption('2x2');
        await expect(page.locator('div[tabindex="-1"]:has(canvas)')).toHaveCount(4);
        await expect(page.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible();
      }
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
      p.on('requestfailed', (r) => {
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
        // Less one, as bars the stream brings during the load also count towards the cap.
        .toBeGreaterThanOrEqual(loadedBars - 1);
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
        `CPU ${rate}x${in2x2}: ${loaded} bars loaded, ${gaps.length} frames: ${fps.toFixed(1)} fps, p95 frame ${percentile(gaps, 95).toFixed(1)} ms`,
      );
      expect(fps).toBeGreaterThanOrEqual(55);
    });
  }
});
