// SPDX-License-Identifier: AGPL-3.0-only

import type { MouseEvent } from 'react';

/**
 * An external link's click handler: in the desktop app, whose window shows only Wickframe, it asks
 * the app to open the link in the system browser instead.
 */
export function openExternal(e: MouseEvent<HTMLAnchorElement>) {
  if (!document.cookie.split('; ').includes('wickframe_shell=desktop')) return;
  e.preventDefault();
  void fetch(`/desktop/open?url=${encodeURIComponent(e.currentTarget.href)}`, { method: 'POST' });
}
