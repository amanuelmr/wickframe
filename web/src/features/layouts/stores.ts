// SPDX-License-Identifier: AGPL-3.0-only

import { ProblemError } from '../../api/fetch';
import {
  getLayout,
  type Layout,
  type LayoutConflict,
  updateLayout,
} from '../../api/generated/wickframe';
import { sharedConnection } from '../../realtime/candles';
import { type LayoutAPI, LayoutStore, Refused, Stale } from './layout-store';

const api: LayoutAPI = {
  update: async (id, version, patch) => {
    try {
      return await updateLayout(id, patch, { headers: { 'If-Match': `"${version}"` } });
    } catch (err) {
      if (!(err instanceof ProblemError)) throw err;
      const { status, detail, title } = err.problem;
      if (status === 412) throw new Stale((err.problem as unknown as LayoutConflict).layout);
      if (status >= 400 && status < 500) throw new Refused(detail || title);
      throw err;
    }
  },
};

// One per layout, so its unsaved changes outlive a switch to another layout.
const stores = new Map<string, LayoutStore>();
const unfollow = new Map<string, () => void>();

/**
 * The store of a layout, made from it as read if there is none yet. It follows the changes
 * that other tabs and users make to the layout.
 */
export function layoutStore(layout: Layout): LayoutStore {
  let store = stores.get(layout.id);
  if (!store) {
    const s = new LayoutStore(layout, api);
    store = s;
    stores.set(layout.id, s);
    if (typeof WebSocket === 'function') {
      const stop = sharedConnection().follow({
        layout: layout.id,
        onChange: (what) => {
          if (what !== 'drawings')
            void getLayout(layout.id).then(
              (l) => s.take(l),
              () => {},
            );
        },
        onError: (code) => {
          if (code === 'not_found') s.lost();
        },
      });
      unfollow.set(layout.id, stop);
    }
  }
  return store;
}

export function forgetLayout(id: string): void {
  stores.delete(id);
  unfollow.get(id)?.();
  unfollow.delete(id);
}
