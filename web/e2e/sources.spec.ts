// SPDX-License-Identifier: AGPL-3.0-only

import { expect, firstPaintMark, mark, test } from './fixtures';

test('add a source, disable it, enable it again and delete it', async ({ page, context }) => {
  await page.goto('/settings/sources');
  await page.getByRole('combobox', { name: 'Add a source' }).selectOption('fake');
  await page.getByLabel('Name').fill('Second market');
  await page.getByLabel(/^Slug/).fill('second');
  await page.getByRole('button', { name: 'Add' }).click();
  const row = page.getByRole('row').filter({ hasText: 'Second market' });
  await expect(row).toContainText('Connected');

  const chart = await context.newPage();
  await chart.goto('/?symbol=second:DEMO');
  await mark(chart, firstPaintMark);
  await expect(chart.getByText(/^Data from Second market · Connected/)).toBeVisible();
  await expect(chart.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible();

  // It changes once the server has the change.
  const enabled = page.getByRole('checkbox', { name: 'Second market enabled' });
  await enabled.click();
  await expect(enabled).not.toBeChecked();
  await expect(row).toContainText('Disabled');
  await expect(chart.getByText('Source disabled')).toBeVisible();

  await enabled.click();
  await expect(enabled).toBeChecked();
  await expect(row).toContainText('Connected');
  await expect(chart.getByText('Source disabled')).toBeHidden();

  await page.getByRole('button', { name: 'Delete Second market' }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  // The chart's saved layout uses the source, so it asks again.
  await page.getByRole('button', { name: 'Delete anyway' }).click();
  await expect(row).toHaveCount(0);
});
