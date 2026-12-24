// SPDX-License-Identifier: AGPL-3.0-only

import { expect, firstPaintMark, mark, test } from './fixtures';

test('search a symbol, change the timeframe, add RSI, and the layout outlives a reload', async ({
  page,
  request,
}) => {
  const added = await request.post('/api/v1/sources', {
    data: { connector: 'fake', name: 'Second market', slug: 'second' },
  });
  expect(added.status()).toBe(201);

  await page.goto('/');
  await mark(page, firstPaintMark);
  await page.getByRole('searchbox', { name: 'Search symbols' }).first().fill('DEMO');
  await page
    .getByRole('list', { name: 'Matching instruments' })
    .getByRole('button', { name: /second/ })
    .click();
  await expect(page).toHaveURL(/symbol=second%3ADEMO/);

  await page.getByRole('combobox', { name: 'Timeframe' }).selectOption('5m');
  await expect(page).toHaveURL(/tf=5m/);

  await page.getByRole('combobox', { name: 'Add indicator' }).selectOption('rsi');
  const rsi = page.getByRole('button', { name: 'Remove RSI 14 close' });
  await expect(rsi).toBeVisible();
  // The readout names the indicator at the top of its own pane.
  const pane = page.locator('span').filter({ hasText: /^RSI 14 close$/ });
  await expect(pane).toBeVisible();
  await expect(page.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible();

  await page.goto('/');
  await expect(page).toHaveURL(/symbol=second%3ADEMO/);
  await expect(page.getByRole('combobox', { name: 'Timeframe' })).toHaveValue('5m');
  await expect(rsi).toBeVisible();
  await expect(pane).toBeVisible();
});
