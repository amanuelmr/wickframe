// SPDX-License-Identifier: AGPL-3.0-only

import { expect, firstPaintMark, mark, test } from './fixtures';

test('a 2x2 grid charts each pane in its own timeframe, syncs the interval and outlives a reload', async ({
  page,
  request,
}) => {
  await page.goto('/?symbol=fake:DEMO&tf=1m');
  await mark(page, firstPaintMark);
  const layout = new URL(page.url()).pathname.split('/').at(-1) ?? '';
  const charts = page.locator('div[tabindex="-1"]:has(canvas)');
  const labels = page.getByRole('button', { name: /^fake:DEMO · / });
  await page.getByLabel('Grid').selectOption('2x2');
  await expect(charts).toHaveCount(4);
  await labels.nth(1).click();
  await expect(labels.nth(1)).toHaveAttribute('aria-pressed', 'true');
  await page.getByLabel('Timeframe').selectOption('5m');
  await expect(labels).toHaveText([
    'fake:DEMO · 1m',
    'fake:DEMO · 5m',
    'fake:DEMO · 1m',
    'fake:DEMO · 1m',
  ]);
  await page.getByRole('checkbox', { name: 'Interval' }).check();
  await page.getByLabel('Timeframe').selectOption('15m');
  await expect(labels).toHaveText(Array(4).fill('fake:DEMO · 15m'));

  await expect
    .poll(async () => (await (await request.get(`/api/v1/layouts/${layout}`)).json()).doc)
    .toMatchObject({ grid: '2x2', sync: { interval: true } });
  await page.goto(`/chart/${layout}`);
  await expect(charts).toHaveCount(4);
  await expect(labels).toHaveText(Array(4).fill('fake:DEMO · 15m'));
});
