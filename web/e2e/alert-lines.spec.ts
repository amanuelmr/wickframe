// SPDX-License-Identifier: AGPL-3.0-only

import { expect, firstPaintMark, mark, test } from './fixtures';

test.use({ bars: 3000 });

test('dragging an alert line moves its threshold, and undo puts it back', async ({
  page,
  request,
}) => {
  const candles = await (
    await request.get('/api/v1/candles', {
      params: { instrument: 'fake:DEMO', tf: '1m', to: Date.now(), limit: 50 },
    })
  ).json();
  const level = Math.round(candles.bars.at(-1).c * 100) / 100;
  const created = await (
    await request.post('/api/v1/alerts', {
      data: {
        name: 'At the last close',
        instrument: 'fake:DEMO',
        tf: '1m',
        policy: 'once',
        condition: {
          op: 'crosses_above',
          a: { kind: 'price' },
          b: { kind: 'value', value: level },
        },
      },
    })
  ).json();
  const threshold = async () =>
    (await (await request.get(`/api/v1/alerts/${created.id}`)).json()).condition.b.value;

  await page.goto('/?symbol=fake:DEMO&tf=1m');
  await mark(page, firstPaintMark);
  const chart = page.locator('div[tabindex="-1"]:has(canvas)');
  const box = await chart.boundingBox();
  if (!box) throw new Error('the chart is not shown');
  // The line is where the chart's hover cursor says a drawing can be moved.
  const x = box.x + box.width * 0.3;
  let lineY: number | undefined;
  for (let y = box.y + 5; y < box.y + box.height * 0.8 && lineY === undefined; y += 2) {
    await page.mouse.move(x, y);
    const cursor = await page.evaluate(
      ([px, py]) => {
        const el = document.elementFromPoint(px as number, py as number);
        return el ? getComputedStyle(el).cursor : '';
      },
      [x, y],
    );
    if (!['default', 'crosshair', 'auto', ''].includes(cursor)) lineY = y;
  }
  if (lineY === undefined) throw new Error('no alert line found');
  await page.mouse.down();
  await page.mouse.move(x, lineY - 30, { steps: 5 });
  await page.mouse.up();
  await expect.poll(threshold).toBeGreaterThan(level);
  await page.keyboard.press('Control+z');
  await expect.poll(threshold).toBe(level);
});
