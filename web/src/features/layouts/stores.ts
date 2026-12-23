// SPDX-License-Identifier: AGPL-3.0-only

import { ProblemError } from '../../api/fetch';
import { type Layout, type LayoutConflict, updateLayout } from '../../api/generated/wickframe';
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

/** The store of a layout, made from it as read if there is none yet. */
export function layoutStore(layout: Layout): LayoutStore {
  let store = stores.get(layout.id);
  if (!store) {
    store = new LayoutStore(layout, api);
    stores.set(layout.id, store);
  }
  return store;
}

export function forgetLayout(id: string): void {
  stores.delete(id);
}
