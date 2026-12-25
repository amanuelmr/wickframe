// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, test } from 'vitest';
import { prependOlder, upsert } from '../../chart/model/bars';
import { type OlderPage, ScrollBack, type ScrollBackState } from './scroll-back';

type Bar = { t: number; c: number };
type Page = OlderPage & { bars: Bar[] };

const bars = (from: number, to: number) =>
  Array.from({ length: to - from + 1 }, (_, i) => ({ t: from + i, c: 1 }));

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

/** A chart of bars that is near its start while near is true, and a source of pages by their to. */
function rig(
  pages: Record<number, Page | Promise<Page>>,
  opts = { maxBars: 20_000, pageSize: 10 },
) {
  const r = {
    shown: [] as Bar[],
    near: true,
    asked: [] as { to: number; limit: number; signal: AbortSignal }[],
    states: [] as ScrollBackState[],
  };
  const scroll = new ScrollBack<Page>({
    load: async (to, limit, signal) => {
      r.asked.push({ to, limit, signal });
      const page = pages[to];
      if (!page) throw new Error(`no page to ${to}`);
      return page;
    },
    prepend: (page) => {
      r.shown = prependOlder(r.shown, page.bars);
    },
    nearStart: () => r.near,
    count: () => r.shown.length,
    onState: (s) => r.states.push(s),
    ...opts,
  });
  return { r, scroll };
}

describe('ScrollBack', () => {
  test('pages on through short and empty pages until the history is complete', async () => {
    const { r, scroll } = rig({
      989: { bars: bars(985, 989), nextTo: 984, complete: false }, // short
      984: { bars: [], nextTo: 500, complete: false }, // empty
      500: { bars: bars(491, 500), nextTo: 490, complete: true },
    });
    r.shown = bars(990, 999);
    scroll.resume({ nextTo: 989, complete: false });
    await settle();

    expect(r.asked.map((a) => a.to)).toEqual([989, 984, 500]);
    expect(r.shown.map((b) => b.t)).toEqual([...bars(491, 500), ...bars(985, 999)].map((b) => b.t));
    // Complete: nothing more is asked for, and the start of history is shown while near it.
    scroll.check();
    expect(r.asked).toHaveLength(3);
    expect(r.states.at(-1)).toBe('start');
    r.near = false;
    scroll.check();
    expect(r.states.at(-1)).toBe('idle');
  });

  test('asks only while the view is near the oldest bar', async () => {
    const { r, scroll } = rig({
      989: { bars: bars(980, 989), nextTo: 979, complete: false },
      979: { bars: bars(970, 979), nextTo: 969, complete: false },
    });
    r.near = false;
    scroll.resume({ nextTo: 989, complete: false });
    await settle();
    expect(r.asked).toHaveLength(0);

    r.near = true;
    scroll.check();
    r.near = false; // the prepended page moved the view away from the start
    await settle();
    expect(r.asked.map((a) => a.to)).toEqual([989]);
  });

  test('a switch during a load aborts it, and its page is never shown', async () => {
    let answer: (p: Page) => void = () => {};
    const { r, scroll } = rig({ 989: new Promise<Page>((resolve) => (answer = resolve)) });
    r.shown = bars(990, 999);
    scroll.resume({ nextTo: 989, complete: false });
    await settle();
    expect(r.states).toEqual(['loading']);

    scroll.pause(); // as the chart does when the symbol or timeframe changes
    answer({ bars: bars(980, 989), nextTo: 979, complete: false });
    await settle();

    expect(r.asked[0]?.signal.aborted).toBe(true);
    expect(r.shown.map((b) => b.t)).toEqual(bars(990, 999).map((b) => b.t));
    expect(r.states).toEqual(['loading', 'idle']);
  });

  test('a live bar and a correction that arrive during a load are kept', async () => {
    let answer: (p: Page) => void = () => {};
    const { r, scroll } = rig({ 989: new Promise<Page>((resolve) => (answer = resolve)) });
    r.shown = bars(990, 999);
    scroll.resume({ nextTo: 989, complete: false });
    await settle();

    upsert(r.shown, { t: 1000, c: 1 }); // a new bar
    upsert(r.shown, { t: 999, c: 2 }); // a correction of a shown one
    answer({ bars: bars(980, 990), nextTo: 979, complete: true }); // overlaps the oldest shown
    await settle();

    expect(r.shown.map((b) => b.t)).toEqual(bars(980, 1000).map((b) => b.t));
    expect(r.shown.find((b) => b.t === 999)?.c).toBe(2);
  });

  test('stops at the most bars, asking for no more than fit', async () => {
    const { r, scroll } = rig(
      {
        989: { bars: bars(980, 989), nextTo: 979, complete: false },
        979: { bars: bars(975, 979), nextTo: 974, complete: false },
      },
      { maxBars: 25, pageSize: 10 },
    );
    r.shown = bars(990, 999);
    scroll.resume({ nextTo: 989, complete: false });
    await settle();

    expect(r.asked.map((a) => [a.to, a.limit])).toEqual([
      [989, 10],
      [979, 5],
    ]);
    expect(r.shown).toHaveLength(25);
    expect(r.states.at(-1)).toBe('capped');
  });

  test('a reload that keeps older bars keeps where the next page ends', async () => {
    const { r, scroll } = rig({ 979: { bars: bars(970, 979), complete: true } });
    r.near = false;
    r.shown = bars(980, 999);
    scroll.resume({ nextTo: 979, complete: false });
    scroll.pause(); // a reload of the newest bars
    scroll.resume();
    r.near = true;
    scroll.check();
    await settle();
    expect(r.asked.map((a) => a.to)).toEqual([979]);
  });
});
