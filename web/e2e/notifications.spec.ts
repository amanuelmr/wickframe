// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from './fixtures';

test('make a webhook channel, test it and have an alert notify it', async ({ page }) => {
  await page.goto('/settings/notifications');
  await page.getByRole('combobox', { name: 'Add a channel' }).selectOption('webhook');
  await page.getByLabel('Name', { exact: true }).fill('Bot');
  // Loopback is refused unless the operator allows it, so nothing is sent.
  await page.getByLabel('URL', { exact: true }).fill('http://127.0.0.1:9/hook');
  await page.getByLabel(/^Allow plain http/).fill('true');
  await page.getByRole('button', { name: 'Add' }).click();
  await expect(page.getByLabel('Signing secret', { exact: true })).toHaveValue(/^whsec_/);
  await page.getByRole('button', { name: 'Done' }).click();
  await expect(page.getByLabel('Signing secret', { exact: true })).toHaveCount(0);
  const row = page.getByRole('row').filter({ hasText: 'Bot' });
  await expect(row).toContainText('signingSecret');

  await page.getByRole('button', { name: 'Edit Bot' }).click();
  const secret = page.getByLabel(/^Signing secret/);
  await expect(secret).toHaveValue('');
  await expect(secret).toHaveAttribute('placeholder', 'set');
  await page.getByRole('button', { name: 'Cancel' }).click();

  await page.getByRole('button', { name: 'Test Bot' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Test failed' })).toContainText(
    'blocked',
  );

  await page.goto('/');
  await page.getByRole('button', { name: 'Alert' }).click();
  const form = page.getByRole('form', { name: 'New alert' });
  await form.getByLabel('Name', { exact: true }).fill('Over 1');
  await form.getByLabel('Condition').selectOption('greater_than');
  await form.getByLabel('Value', { exact: true }).fill('1');
  await form.getByLabel('Fires').selectOption('once');
  await form.getByRole('checkbox', { name: /Bot/ }).check();
  await form.getByRole('button', { name: 'Create alert' }).click();
  await expect(form).toHaveCount(0);

  await page.goto('/alerts');
  await page.getByRole('button', { name: 'History of Over 1' }).click();
  const delivery = page.getByRole('row').filter({ hasText: 'Bot' });
  await expect(delivery).toContainText('Failed', { timeout: 15_000 });
  await expect(delivery).toContainText('blocked');
  await expect(delivery.getByRole('button', { name: 'Retry to Bot' })).toBeVisible();
  await delivery.getByRole('button', { name: 'Attempts to Bot' }).click();
  await expect(page.getByText(/failed for good/)).toBeVisible();
});
