// SPDX-License-Identifier: AGPL-3.0-only

import type { Page } from '@playwright/test';
import { expect, test } from './fixtures';

const routes = [
  '/',
  '/alerts',
  '/watchlists',
  '/settings/data',
  '/settings/sources',
  '/settings/import',
  '/settings/notifications',
];

/** What Tab reaches, in order, until focus comes back round; fails on a trap or a hidden focus. */
async function tabThrough(page: Page, route: string) {
  const seen: string[] = [];
  for (let i = 0; i < 150; i++) {
    await page.keyboard.press('Tab');
    const f = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null;
      if (!el || el === document.body) return null;
      const s = getComputedStyle(el);
      const r = el.getBoundingClientRect();
      const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      return {
        name: `${el.tagName.toLowerCase()} ${el.getAttribute('aria-label') ?? el.textContent?.trim().slice(0, 30) ?? ''}`,
        ring: s.outlineStyle !== 'none' && s.outlineWidth !== '0px',
        // Focus not obscured (2.4.11): some of it is in view and not under another element.
        shown:
          r.bottom > 0 &&
          r.top < innerHeight &&
          (top === null || el.contains(top) || top.contains(el)),
      };
    });
    if (f === null || seen[0] === f.name) return seen;
    expect(f.ring, `${route}: ${f.name} shows no focus ring`).toBe(true);
    expect(f.shown, `${route}: ${f.name} is focused out of sight`).toBe(true);
    seen.push(f.name);
  }
  throw new Error(
    `${route}: Tab never came back round, a keyboard trap? ${seen.slice(-5).join(', ')}`,
  );
}

test('Tab reaches every control of every route with a visible focus and no trap (WCAG 2.1.1, 2.1.2, 2.4.7, 2.4.11)', async ({
  page,
}) => {
  for (const route of routes) {
    await page.goto(route);
    await page.waitForLoadState('networkidle');
    const seen = await tabThrough(page, route);
    expect(seen.length, `${route}: nothing takes focus`).toBeGreaterThan(3);
  }
});

/** The elements that stick out of a 320 px window, other than those scrolled in their own box. */
async function tooWide(page: Page, route: string) {
  await page.goto(route);
  await page.waitForLoadState('networkidle');
  const wide = await page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('body *')]
      .filter((el) => el.getBoundingClientRect().right > 321)
      .filter((el) => !el.parentElement || el.parentElement.getBoundingClientRect().right <= 321)
      .filter((el) => {
        // Content that scrolls inside its own box, such as a data table, doesn't widen the page.
        for (let a = el.parentElement; a; a = a.parentElement)
          if (getComputedStyle(a).overflowX !== 'visible') return false;
        return true;
      })
      .map((el) => `${el.tagName.toLowerCase()} ${el.textContent?.trim().slice(0, 30)}`),
  );
  expect(wide, `${route}: wider than the window`).toEqual([]);
}

test('every route reflows to 320 CSS pixels without scrolling sideways (WCAG 1.4.10)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 640 });
  for (const route of routes) await tooWide(page, route);
});

test.describe('server mode', () => {
  test.use({ mode: 'server' });

  test('the sign-in, setup and admin screens reflow to 320 CSS pixels (WCAG 1.4.10)', async ({
    page,
    server,
  }) => {
    await page.setViewportSize({ width: 320, height: 640 });
    await tooWide(page, '/setup');
    const setUp = await page.request.post('/api/v1/setup', {
      data: { token: server.setupToken, username: 'root', password: 'a long admin password' },
    });
    expect(setUp.ok()).toBe(true);
    for (const route of [
      '/settings/users',
      '/settings/audit',
      '/settings/tokens',
      '/settings/security',
      '/settings/password',
    ])
      await tooWide(page, route);
    await page.request.delete('/api/v1/session');
    await tooWide(page, '/');
  });
});

test('text spaced as 1.4.12 asks loses nothing to clipping or overlap', async ({ page }) => {
  for (const route of routes) {
    await page.goto(route);
    await page.waitForLoadState('networkidle');
    // Set through the CSSOM: the Content Security Policy refuses an injected style element.
    const clipped = await page.evaluate(() => {
      for (const el of document.querySelectorAll<HTMLElement>('body *')) {
        el.style.lineHeight = '1.5';
        el.style.letterSpacing = '0.12em';
        el.style.wordSpacing = '0.16em';
      }
      for (const p of document.querySelectorAll<HTMLElement>('p')) p.style.marginBottom = '2em';
      return [...document.querySelectorAll<HTMLElement>('body *')]
        .filter((el) => {
          const s = getComputedStyle(el);
          const hides =
            s.overflow === 'hidden' || s.overflowX === 'hidden' || s.textOverflow === 'ellipsis';
          return (
            hides &&
            // Screen-reader-only text is clipped to a pixel on purpose.
            el.clientWidth > 1 &&
            el.childElementCount === 0 &&
            el.textContent?.trim() &&
            el.scrollWidth > el.clientWidth + 1
          );
        })
        .map((el) => el.textContent?.trim().slice(0, 30));
    });
    expect(clipped, `${route}: text clipped`).toEqual([]);
  }
});

test('reduced motion turns animations and transitions off (WCAG 2.3.3)', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('/');
  await page.waitForLoadState('networkidle');
  const moving = await page.evaluate(
    () =>
      [...document.querySelectorAll('*')].filter((el) => {
        const s = getComputedStyle(el);
        const longest = (v: string) =>
          Math.max(
            ...v.split(',').map((d) => Number.parseFloat(d) * (d.trim().endsWith('ms') ? 1 : 1000)),
          );
        return (
          longest(s.transitionDuration) > 1 ||
          (s.animationName !== 'none' && longest(s.animationDuration) > 1)
        );
      }).length,
  );
  expect(moving).toBe(0);
});

test.describe('with stored bars', () => {
  test.use({ bars: 300 });

  test('the keyboard pans and zooms the chart, and the data table follows (NFR-UX-02)', async ({
    page,
  }) => {
    await page.goto('/');
    await page.getByRole('button', { name: 'Data table' }).click();
    const table = page.getByRole('table', { name: /the bars in view/ });
    const newest = table.getByRole('rowheader').first();
    await expect(newest).toBeVisible();
    const before = await newest.textContent();

    await page.getByRole('application', { name: /fake:DEMO/ }).focus();
    await page.keyboard.press('ArrowLeft');
    await expect(newest).not.toHaveText(before ?? '');
    const utc = (t: string | null) => Date.parse(`${t?.replace(' ', 'T')}Z`);
    expect(utc(await newest.textContent())).toBeLessThan(utc(before));
    const rows = await table.getByRole('row').count();
    await page.keyboard.press('+');
    await expect.poll(() => table.getByRole('row').count()).toBeLessThan(rows);
    const zoomed = await table.getByRole('row').count();
    await page.keyboard.press('-');
    await expect.poll(() => table.getByRole('row').count()).toBeGreaterThan(zoomed);

    // The same without the keyboard or a drag: the View buttons (WCAG 2.5.7).
    const view = page.getByRole('group', { name: 'View' });
    const panned = await newest.textContent();
    await view.getByRole('button', { name: 'Pan left' }).click();
    await expect(newest).not.toHaveText(panned ?? '');
    await view.getByRole('button', { name: 'Reset view' }).click();
    // Back to the newest bars, of which the fake source may have made another meanwhile.
    await expect
      .poll(async () => utc(await newest.textContent()))
      .toBeGreaterThanOrEqual(utc(before));
  });
});
