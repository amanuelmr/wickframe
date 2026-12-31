// SPDX-License-Identifier: AGPL-3.0-only

import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { expect, test } from './fixtures';

// WCAG 2.2 AA in axe's terms; manual checks are in docs/accessibility.md.
const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];

/** Fails on any serious or critical axe violation on the page as it is now. */
async function audit(page: Page, state: string) {
  const { violations } = await new AxeBuilder({ page }).withTags(tags).analyze();
  const blocking = violations
    .filter((v) => v.impact === 'serious' || v.impact === 'critical')
    .map(
      (v) =>
        `${v.id} (${v.impact}): ${v.help} at ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`,
    );
  expect(blocking, `${state}: serious or critical accessibility violations`).toEqual([]);
}

const personalRoutes = [
  '/',
  '/alerts',
  '/watchlists',
  '/settings/data',
  '/settings/sources',
  '/settings/import',
  '/settings/notifications',
];
const serverRoutes = [
  '/settings/users',
  '/settings/audit',
  '/settings/tokens',
  '/settings/security',
  '/settings/password',
];

for (const scheme of ['light', 'dark'] as const) {
  test.describe(`WCAG 2.2 AA, ${scheme} theme`, () => {
    test.beforeEach(async ({ page }) => page.emulateMedia({ colorScheme: scheme }));

    test('personal mode routes', async ({ page }) => {
      for (const route of personalRoutes) {
        await page.goto(route);
        await page.getByRole('main').waitFor();
        await page.waitForLoadState('networkidle');
        await audit(page, route);
      }
    });

    test('the chart with its panels, menus and forms open', async ({ page }) => {
      await page.goto('/');
      await page.waitForLoadState('networkidle');
      await page.getByRole('button', { name: 'Untitled' }).click();
      await audit(page, 'chart, layout menu open');
      await page.keyboard.press('Escape');
      await page.getByRole('button', { name: 'Watchlist', exact: true }).click();
      await audit(page, 'chart, watchlist open');
      await page.getByRole('button', { name: 'Alert', exact: true }).click();
      await page.getByRole('button', { name: 'Create alert' }).waitFor();
      await audit(page, 'chart, alert form open');
    });

    test.describe('with stored bars', () => {
      test.use({ bars: 300 });

      test('the chart as a data table', async ({ page }) => {
        await page.goto('/');
        await page.getByRole('button', { name: 'Data table' }).click();
        const table = page.getByRole('table', { name: /the bars in view/ });
        await expect(table.getByRole('rowheader').first()).toBeVisible();
        await audit(page, 'chart, data table shown');
      });

      test('a selected drawing with its position form open', async ({ page }) => {
        await page.goto('/');
        const box = await page.locator('div[tabindex="-1"]:has(canvas)').boundingBox();
        if (!box) throw new Error('the chart is not shown');
        await page
          .getByRole('toolbar', { name: 'Drawing tools' })
          .getByRole('button', { name: 'Trend line' })
          .click();
        await page.mouse.click(box.x + box.width * 0.3, box.y + box.height * 0.3);
        await page.mouse.click(box.x + box.width * 0.5, box.y + box.height * 0.5);
        await page.getByText('Position', { exact: true }).click();
        await page.getByRole('button', { name: 'Move' }).waitFor();
        await audit(page, 'chart, drawing selected, position form open');
      });
    });

    test('settings forms open', async ({ page }) => {
      for (const [route, select] of [
        ['/settings/sources', 'Add a source'],
        ['/settings/notifications', 'Add a channel'],
      ] as const) {
        await page.goto(route);
        await page.getByRole('combobox', { name: select }).selectOption({ index: 1 });
        await page.waitForLoadState('networkidle');
        await audit(page, `${route}, ${select} form open`);
      }
    });

    test.describe('server mode', () => {
      test.use({ mode: 'server' });

      test('setup, sign-in and the signed-in routes', async ({ page, server }) => {
        await page.goto('/setup');
        await page.waitForLoadState('networkidle');
        await audit(page, '/setup, signed out');
        await page.getByLabel('Setup token').fill('not the token');
        await page.getByLabel('Admin username').fill('root');
        await page.getByLabel(/^Password/).fill('a long admin password');
        await page.getByRole('button', { name: 'Make the admin' }).click();
        await page.getByRole('alert').waitFor();
        await audit(page, '/setup, wrong token shown');
        const setUp = await page.request.post('/api/v1/setup', {
          data: { token: server.setupToken, username: 'root', password: 'a long admin password' },
        });
        expect(setUp.ok()).toBe(true);
        for (const route of ['/', ...personalRoutes.slice(1), ...serverRoutes]) {
          await page.goto(route);
          await page.waitForLoadState('networkidle');
          await audit(page, `${route}, signed in`);
        }
        await page.goto('/settings/users');
        await page.getByRole('heading', { name: 'Add a user' }).waitFor();
        await audit(page, '/settings/users, add a user form');
        await page.goto('/');
        await page.getByRole('button', { name: 'Untitled' }).click();
        await page.getByRole('button', { name: /^Share/ }).click();
        await page.getByRole('heading', { name: /^Share/ }).waitFor();
        await audit(page, 'chart, share dialog open');

        await page.request.delete('/api/v1/session');
        await page.goto('/');
        await page.waitForLoadState('networkidle');
        await audit(page, 'sign-in, signed out');
        await page.getByLabel('Username').fill('root');
        await page.getByLabel('Password').fill('not the password');
        await page.getByRole('button', { name: 'Sign in', exact: true }).click();
        await page.getByRole('alert').waitFor();
        await audit(page, 'sign-in, wrong password shown');
      });
    });
  });
}
