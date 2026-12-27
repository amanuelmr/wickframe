// SPDX-License-Identifier: AGPL-3.0-only

import { readFile } from 'node:fs/promises';
import type { APIRequestContext, Page } from '@playwright/test';
import { expect, firstPaintMark, mark, test } from './fixtures';

test.use({
  bars: 3000,
  deviceScaleFactor: 2,
  // Emulated alone, the scale reaches devicePixelRatio but not the device-pixel box the
  // library sizes its canvases by, so they would stay at one pixel per CSS pixel.
  launchOptions: { args: ['--force-device-scale-factor=2'] },
});

type Stored = { id: string; tool: string; anchors: { t: number; p: number }[] };

async function open(page: Page) {
  await page.goto('/?symbol=fake:DEMO&tf=1m');
  await mark(page, firstPaintMark);
  const layout = new URL(page.url()).pathname.split('/').at(-1) ?? '';
  const chart = page.locator('div[tabindex="-1"]:has(canvas)');
  const box = await chart.boundingBox();
  if (!box) throw new Error('the chart is not shown');
  // A point at fractions of the chart's width and height.
  const at = (x: number, y: number) => ({ x: box.x + x * box.width, y: box.y + y * box.height });
  return { layout, chart, at };
}

const stored = async (request: APIRequestContext, layout: string): Promise<Stored[]> => {
  const res = await request.get('/api/v1/drawings', {
    params: { layout, instrument: 'fake:DEMO' },
  });
  return (await res.json()).items;
};

async function place(page: Page, tool: string, points: { x: number; y: number }[]) {
  await page
    .getByRole('toolbar', { name: 'Drawing tools' })
    .getByRole('button', { name: tool })
    .click();
  for (const p of points) await page.mouse.click(p.x, p.y);
  await page.keyboard.press('Escape');
}

test('each new tool draws from its clicks and is kept with its anchors', async ({
  page,
  request,
}) => {
  const { layout, at } = await open(page);
  await place(page, 'Parallel channel', [at(0.1, 0.3), at(0.25, 0.25), at(0.25, 0.4)]);
  await place(page, 'Fib extension', [at(0.3, 0.6), at(0.4, 0.3), at(0.45, 0.5)]);
  // A position takes its entry and target; its stop mirrors the target.
  await place(page, 'Long/short position', [at(0.5, 0.5), at(0.6, 0.35)]);
  await place(page, 'Price range', [at(0.65, 0.3), at(0.7, 0.5)]);
  await place(page, 'Date range', [at(0.75, 0.4), at(0.85, 0.45)]);

  await expect
    .poll(async () => (await stored(request, layout)).map((d) => [d.tool, d.anchors.length]))
    .toEqual([
      ['parallel_channel', 3],
      ['fib_extension', 3],
      ['position', 3],
      ['price_range', 2],
      ['date_range', 2],
    ]);
  const [, , position] = await stored(request, layout);
  const [entry, target, stop] = position?.anchors ?? [];
  expect(stop?.p).toBeCloseTo(2 * (entry?.p ?? 0) - (target?.p ?? 0), 6);
  expect(stop?.t).toBe(target?.t);
});

test('a scale change keeps the drawings where they are anchored', async ({ page, request }) => {
  const { layout, at } = await open(page);
  await place(page, 'Price range', [at(0.2, 0.3), at(0.3, 0.5)]);
  await expect.poll(async () => (await stored(request, layout)).length).toBe(1);
  const before = await stored(request, layout);

  for (const scale of ['Logarithmic', 'Percentage']) {
    await page.getByTitle(`${scale} scale`).click();
    await expect(page).toHaveURL(scale === 'Logarithmic' ? /scale=log/ : /scale=percent/);
    // A range drawn in this scale is found where it is shown, as its anchors map both ways alike.
    await place(page, 'Price range', [at(0.6, 0.35), at(0.7, 0.55)]);
    await expect.poll(async () => (await stored(request, layout)).length).toBe(2);
    const middle = at(0.65, 0.45);
    await page.mouse.click(middle.x, middle.y);
    await page
      .getByRole('toolbar', { name: 'Drawing tools' })
      .getByRole('button', { name: 'Delete' })
      .click();
    await expect.poll(async () => stored(request, layout)).toEqual(before);
  }
});

test('the chart exports as a PNG at the device pixel ratio, named after the symbol and day', async ({
  page,
}) => {
  const { chart, at } = await open(page);
  await place(page, 'Date range', [at(0.4, 0.4), at(0.6, 0.5)]);
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    page.getByRole('button', { name: 'Export PNG' }).click(),
  ]);
  expect(download.suggestedFilename()).toMatch(/^DEMO-1m-\d{4}-\d{2}-\d{2}\.png$/);
  const png = (await readFile(await download.path())).toString('base64');
  const size = await page.evaluate(async (data) => {
    const bytes = Uint8Array.from(atob(data), (c) => c.charCodeAt(0));
    const image = await createImageBitmap(new Blob([bytes], { type: 'image/png' }));
    return { width: image.width, height: image.height };
  }, png);
  const css = await chart.evaluate((el) => ({ width: el.clientWidth, height: el.clientHeight }));
  expect(size.width).toBe(css.width * 2);
  // The legend above the chart and the attribution below it.
  expect(size.height).toBeGreaterThan(css.height * 2);
});

test('a drawing changed in one tab shows in another tab of the layout without a reload', async ({
  page,
  context,
}) => {
  const { at } = await open(page);
  const other = await context.newPage();
  await other.goto(page.url());
  await mark(other, firstPaintMark);

  await page
    .getByRole('toolbar', { name: 'Drawing tools' })
    .getByRole('button', { name: 'Price range' })
    .click();
  await page.mouse.click(at(0.2, 0.3).x, at(0.2, 0.3).y);
  await page.mouse.click(at(0.3, 0.5).x, at(0.3, 0.5).y);
  await page.getByRole('button', { name: 'Hide', exact: true }).click();

  await expect(other.getByRole('button', { name: 'Show 1 hidden' })).toBeVisible();
  await other.getByRole('button', { name: 'Show 1 hidden' }).click();
  await expect(page.getByRole('button', { name: 'Show 1 hidden' })).toBeHidden();
});
