// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import type { Drawing as Stored } from '../../api/generated/wickframe';
import type { Drawing } from '../../chart/drawings/drawing';
import { Conflict, type DrawingAPI, DrawingStore, type SaveState } from './drawing-store';

const line = (id: string, p = 100, z = 0): Drawing => ({
  id,
  tool: 'trend_line',
  anchors: [
    { t: 0, p },
    { t: 60_000, p: p + 1 },
  ],
  style: { color: 'ink', width: 2, dash: false },
  z,
  locked: false,
  hidden: false,
});
const stored = (d: Drawing, version: number): Stored => ({ ...d, v: 1, version });

/** A server that keeps versions and refuses stale changes as the real one does. */
function server(initial: Stored[] = []) {
  let rows = [...initial];
  const batches: { upserts: Stored[]; deletes: { id: string; version: number }[] }[] = [];
  let fail = 0;
  const api: DrawingAPI = {
    list: async () => rows,
    batch: async (upserts, deletes) => {
      batches.push({ upserts, deletes });
      if (fail > 0) {
        fail--;
        throw new Error('offline');
      }
      const version = (id: string) => rows.find((r) => r.id === id)?.version ?? 0;
      if (
        upserts.some((u) => u.version !== version(u.id)) ||
        deletes.some((d) => d.version !== version(d.id))
      )
        throw new Conflict(rows);
      for (const u of upserts)
        rows = [...rows.filter((r) => r.id !== u.id), { ...u, version: u.version + 1 }];
      rows = rows.filter((r) => !deletes.some((d) => d.id === r.id));
      return rows;
    },
  };
  return {
    api,
    batches,
    failNext: () => {
      fail++;
    },
    edit: (r: Stored) => {
      rows = [...rows.filter((x) => x.id !== r.id), r];
    },
  };
}

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
});

describe('DrawingStore', () => {
  test('saves edits made close together in one batch, with the version each was made to', async () => {
    const s = server();
    const store = new DrawingStore(s.api);
    await store.load();
    store.apply({ kind: 'put', drawing: line('a') });
    store.apply({ kind: 'put', drawing: line('b') });
    store.apply({ kind: 'put', drawing: line('a', 105) });
    expect(s.batches).toEqual([]);
    await vi.advanceTimersByTimeAsync(500);
    expect(s.batches).toEqual([
      { upserts: [stored(line('a', 105), 0), stored(line('b'), 0)], deletes: [] },
    ]);
    store.apply({ kind: 'put', drawing: line('a', 110) });
    store.apply({ kind: 'delete', id: 'b' });
    await vi.advanceTimersByTimeAsync(500);
    expect(s.batches[1]).toEqual({
      upserts: [stored(line('a', 110), 1)],
      deletes: [{ id: 'b', version: 1 }],
    });
  });

  test('sends nothing for a drawing deleted before it was saved', async () => {
    const s = server();
    const store = new DrawingStore(s.api);
    await store.load();
    store.apply({ kind: 'put', drawing: line('a') });
    store.apply({ kind: 'delete', id: 'a' });
    await vi.advanceTimersByTimeAsync(500);
    expect(s.batches).toEqual([]);
    expect(store.drawings).toEqual([]);
  });

  test('applies the user’s edit again on top of a drawing changed elsewhere', async () => {
    const s = server([stored(line('a'), 1), stored(line('b'), 1)]);
    const store = new DrawingStore(s.api);
    const states: (SaveState | undefined)[] = [];
    store.subscribe((_, state) => states.push(state));
    await store.load();
    // Another tab moves a and adds c.
    s.edit(stored(line('a', 200), 2));
    s.edit(stored(line('c', 300, 2), 1));
    store.apply({ kind: 'put', drawing: line('a', 150) });
    await vi.runAllTimersAsync();
    expect(states).toEqual([undefined, 'conflict', 'saved']);
    expect(s.batches.at(-1)).toEqual({ upserts: [stored(line('a', 150), 2)], deletes: [] });
    expect(store.drawings.map((d) => [d.id, d.anchors[0]?.p])).toEqual([
      ['b', 100],
      ['a', 150],
      ['c', 300],
    ]);
  });

  test('keeps an edit that failed to save and tries again', async () => {
    const s = server();
    const store = new DrawingStore(s.api);
    const states: (SaveState | undefined)[] = [];
    store.subscribe((_, state) => states.push(state));
    await store.load();
    s.failNext();
    store.apply({ kind: 'put', drawing: line('a') });
    await vi.advanceTimersByTimeAsync(500);
    expect(states.at(-1)).toBe('failed');
    await vi.advanceTimersByTimeAsync(5_000);
    expect(states.at(-1)).toBe('saved');
    expect(s.batches).toHaveLength(2);
    expect(s.batches[1]?.upserts).toEqual([stored(line('a'), 0)]);
  });
});
