// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it, vi } from 'vitest';
import { GridSync } from './grid-sync';

const chart = (view = { from: 1, to: 2 }) => ({
  setCrosshair: vi.fn(),
  setView: vi.fn(),
  view: () => view,
});

describe('GridSync', () => {
  it('moves the other charts with the one the pointer is over, when turned on', () => {
    const sync = new GridSync();
    const [a, b, c] = [chart({ from: 10, to: 20 }), chart(), chart()];
    sync.join(0, a);
    sync.join(1, b);
    const leave = sync.join(2, c);
    sync.lead(0);
    sync.crosshairAt(0, 5);
    sync.viewed(0);
    expect(b.setCrosshair).not.toHaveBeenCalled();
    sync.crosshair = true;
    sync.range = true;
    leave();
    sync.crosshairAt(0, 5);
    sync.viewed(0);
    expect(b.setCrosshair).toHaveBeenCalledWith(5);
    expect(b.setView).toHaveBeenCalledWith({ from: 10, to: 20 });
    expect(c.setCrosshair).not.toHaveBeenCalled();
    expect(a.setCrosshair).not.toHaveBeenCalled();
  });

  it('ignores a chart that follows, so it does not echo back', () => {
    const sync = new GridSync();
    sync.crosshair = true;
    sync.range = true;
    const [a, b] = [chart(), chart()];
    sync.join(0, a);
    sync.join(1, b);
    sync.lead(0);
    sync.crosshairAt(1, 5);
    sync.viewed(1);
    expect(a.setCrosshair).not.toHaveBeenCalled();
    expect(a.setView).not.toHaveBeenCalled();
  });
});
