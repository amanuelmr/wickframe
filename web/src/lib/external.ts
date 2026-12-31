// SPDX-License-Identifier: AGPL-3.0-only

/**
 * In the desktop app, whose window shows only Wickframe, sends every click on a link to another
 * site, such as the chart library's attribution logo, to the app to open in the system browser.
 */
export function routeExternalLinks(doc: Document = document) {
  if (!doc.cookie.split('; ').includes('wickframe_shell=desktop')) return;
  doc.addEventListener(
    'click',
    (e) => {
      const a = (e.target as Element | null)?.closest('a[href]');
      if (
        !(a instanceof HTMLAnchorElement) ||
        a.origin === location.origin ||
        !/^https?:$/.test(a.protocol)
      )
        return;
      e.preventDefault();
      void fetch(`/desktop/open?url=${encodeURIComponent(a.href)}`, { method: 'POST' });
    },
    true,
  );
}
