// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, describe, expect, it, vi } from 'vitest';
import { routeExternalLinks } from './external';

// A document per test, so listeners from one test don't reach the next.
const click = (cookie: string, href: string) => {
  const doc = document.implementation.createHTMLDocument();
  vi.spyOn(doc, 'cookie', 'get').mockReturnValue(cookie);
  routeExternalLinks(doc);
  const a = doc.createElement('a');
  a.href = href;
  const inner = doc.createElement('span');
  a.append(inner);
  doc.body.append(a);
  return inner.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
};

describe('routeExternalLinks', () => {
  afterEach(() => vi.restoreAllMocks());

  it('leaves links to the browser outside the desktop app', () => {
    const fetch = vi.spyOn(globalThis, 'fetch');
    expect(click('', 'https://example.test/terms')).toBe(true);
    expect(fetch).not.toHaveBeenCalled();
  });

  it('asks the desktop app to open a link to another site in the system browser', () => {
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(new Response(null, { status: 204 }));
    expect(click('a=1; wickframe_shell=desktop', 'https://example.test/terms?a=1')).toBe(false);
    expect(fetch).toHaveBeenCalledWith(
      `/desktop/open?url=${encodeURIComponent('https://example.test/terms?a=1')}`,
      {
        method: 'POST',
      },
    );
  });

  it('leaves links within Wickframe to the app', () => {
    const fetch = vi.spyOn(globalThis, 'fetch');
    expect(click('wickframe_shell=desktop', `${location.origin}/chart/1`)).toBe(true);
    expect(fetch).not.toHaveBeenCalled();
  });
});
