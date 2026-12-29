// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import type { Layout, LayoutDoc, Pane } from '../../api/generated/wickframe';
import { type LayoutAPI, LayoutStore, Refused, Stale } from './layout-store';

const pane: Pane = {
  instrument: 'binance:BTCUSDT',
  tf: '1h',
  type: 'candles',
  volume: true,
  indicators: [],
};
const doc = (p: Partial<Pane> = {}): LayoutDoc => ({ panes: [{ ...pane, ...p }] });

/** A server that keeps one layout's version and refuses stale changes as the real one does. */
function server() {
  let layout: Layout = {
    id: 'l1',
    name: 'Swing',
    access: 'owner',
    doc: doc(),
    schemaVersion: 1,
    default: true,
    drawings: 0,
    version: 1,
    createdAt: '',
    updatedAt: '',
  };
  let fail = 0;
  let refuse = false;
  const patches: unknown[] = [];
  const api: LayoutAPI = {
    update: async (_, version, patch) => {
      patches.push(patch);
      if (fail > 0) {
        fail--;
        throw new Error('offline');
      }
      if (refuse) throw new Refused('its doc is invalid');
      if (version !== layout.version) throw new Stale(layout);
      // Sent back with its keys in another order, as Postgres does.
      const { doc: d, ...rest } = patch;
      layout = {
        ...layout,
        ...(rest.name !== undefined && { name: rest.name }),
        ...(d && {
          doc: {
            ...d,
            panes: d.panes.map((p) => Object.fromEntries(Object.entries(p).reverse()) as Pane),
          },
        }),
        version: layout.version + 1,
      };
      return layout;
    },
  };
  return {
    api,
    patches,
    stored: () => layout,
    failNext: () => {
      fail++;
    },
    refuse: (on: boolean) => {
      refuse = on;
    },
    /** Another tab's change to the whole doc. */
    changeDoc: (d: LayoutDoc) => {
      layout = { ...layout, doc: d, version: layout.version + 1 };
    },
    /** Another tab's change. */
    change: (p: Partial<Pane>) => {
      layout = {
        ...layout,
        doc: doc({ ...layout.doc.panes[0], ...p }),
        version: layout.version + 1,
      };
    },
  };
}

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
});

describe('LayoutStore', () => {
  test('takes a newer version another user stored, and a change of access, but not an older one', async () => {
    const s = server();
    const store = new LayoutStore(s.stored(), s.api);
    const moved = vi.fn();
    store.onMoved(moved);
    s.change({ tf: '4h' });
    store.take(s.stored());
    expect(store.get().doc).toEqual(doc({ tf: '4h' }));
    expect(moved).toHaveBeenCalledWith(doc({ tf: '4h' }));
    store.take({ ...s.stored(), access: 'read' });
    expect(store.get().layout.access).toBe('read');
    store.take({ ...s.stored(), access: 'read', version: 1, doc: doc({ tf: '1D' }) });
    expect(store.get().doc).toEqual(doc({ tf: '4h' }));
    store.edit(doc({ tf: '1m' }));
    await vi.runAllTimersAsync();
    expect(s.patches).toHaveLength(0);
    expect(store.get().status).toBe('saved');
  });

  test('saves changes made close together in one PATCH and reports saving until it lands', async () => {
    const s = server();
    const store = new LayoutStore(s.stored(), s.api);
    store.edit(doc({ tf: '4h' }));
    store.edit(doc({ tf: '4h', type: 'line' }));
    expect(store.get().status).toBe('saving');
    expect(store.unsaved).toBe(true);
    await vi.runAllTimersAsync();
    expect(s.patches).toHaveLength(1);
    expect(s.stored().doc).toEqual(doc({ tf: '4h', type: 'line' }));
    expect(store.get()).toMatchObject({ status: 'saved', layout: { version: 2 } });
    expect(store.unsaved).toBe(false);
  });

  test('applies a change made to an older version on top of the layout as stored, and says so', async () => {
    const s = server();
    const store = new LayoutStore(s.stored(), s.api);
    const moved = vi.fn();
    store.onMoved(moved);
    s.change({ indicators: [{ id: 'rsi', params: { length: 14 } }] });
    store.edit(doc({ tf: '4h' }));
    await vi.runAllTimersAsync();
    const both = doc({ tf: '4h', indicators: [{ id: 'rsi', params: { length: 14 } }] });
    expect(s.stored().doc).toEqual(both);
    expect(store.get()).toMatchObject({ status: 'saved', doc: both });
    expect(store.get().notice).toMatch(/changed elsewhere/);
    expect(moved).toHaveBeenCalledWith(both);
  });

  test('two stores panning the same layout converge on the last pan without a notice', async () => {
    const s = server();
    const a = new LayoutStore(s.stored(), s.api);
    const b = new LayoutStore(s.stored(), s.api);
    for (const [i, store] of [a, b, a, b, b, a].entries()) {
      store.edit(doc({ range: { from: i * 1_000, to: i * 1_000 + 500 } }));
      await vi.runAllTimersAsync();
    }
    expect(s.stored().doc.panes[0]?.range).toEqual({ from: 5_000, to: 5_500 });
    for (const store of [a, b]) {
      expect(store.get().status).toBe('saved');
      expect(store.get().notice).toBeUndefined();
    }
  });

  test('keeps a refused change back until the user changes the layout again', async () => {
    const s = server();
    const store = new LayoutStore(s.stored(), s.api);
    s.refuse(true);
    store.edit(doc({ tf: '4h' }));
    await vi.runAllTimersAsync();
    expect(store.get()).toMatchObject({
      status: 'refused',
      notice: 'Layout not saved: its doc is invalid',
    });
    expect(store.unsaved).toBe(true);
    await vi.advanceTimersByTimeAsync(120_000);
    expect(s.patches).toHaveLength(1);
    s.refuse(false);
    store.edit(doc({ tf: '1D' }));
    await vi.runAllTimersAsync();
    expect(store.get()).toMatchObject({ status: 'saved', doc: doc({ tf: '1D' }) });
    expect(store.get().notice).toBeUndefined();
  });

  test('retries a failed save after 5 s, doubling', async () => {
    const s = server();
    const store = new LayoutStore(s.stored(), s.api);
    s.failNext();
    s.failNext();
    store.edit(doc({ tf: '4h' }));
    await vi.advanceTimersByTimeAsync(500);
    expect(store.get().status).toBe('failed');
    await vi.advanceTimersByTimeAsync(5_000);
    expect(s.patches).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(9_999);
    expect(s.patches).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(s.stored().doc).toEqual(doc({ tf: '4h' }));
    expect(store.get().status).toBe('saved');
  });

  test('renames after saving the doc, at the version stored', async () => {
    const s = server();
    const store = new LayoutStore(s.stored(), s.api);
    store.edit(doc({ tf: '4h' }));
    s.change({ volume: false });
    await store.change({ name: 'Swing BTC' });
    expect(s.stored()).toMatchObject({ name: 'Swing BTC', doc: doc({ tf: '4h', volume: false }) });
    expect(store.get().layout.name).toBe('Swing BTC');
    s.refuse(true);
    await expect(store.change({ name: 'Taken' })).rejects.toBeInstanceOf(Refused);
  });

  test("keeps another tab's change to one chart of a grid under the user's change to another", async () => {
    const s = server();
    const grid = (a: Partial<Pane>, b: Partial<Pane>): LayoutDoc => ({
      grid: '2',
      sync: { crosshair: true },
      panes: [
        { ...pane, ...a },
        { ...pane, ...b },
      ],
    });
    s.changeDoc(grid({}, {}));
    const store = new LayoutStore(s.stored(), s.api);
    store.edit(grid({ tf: '4h' }, {}));
    s.changeDoc(grid({}, { instrument: 'binance:ETHUSDT' }));
    await vi.runAllTimersAsync();
    expect(s.stored().doc).toEqual(grid({ tf: '4h' }, { instrument: 'binance:ETHUSDT' }));
    store.edit({
      ...grid({ tf: '4h' }, { instrument: 'binance:ETHUSDT' }),
      grid: '1',
      panes: [pane],
    });
    s.changeDoc(grid({ tf: '1D' }, { instrument: 'binance:ETHUSDT' }));
    await vi.runAllTimersAsync();
    expect(s.stored().doc).toEqual({ grid: '1', sync: { crosshair: true }, panes: [pane] });
  });
});
