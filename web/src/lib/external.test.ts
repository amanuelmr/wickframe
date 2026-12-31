// SPDX-License-Identifier: AGPL-3.0-only

import { fireEvent } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { openExternal } from './external';

const click = () => {
  const a = document.createElement('a');
  a.href = 'https://example.test/terms?a=1';
  a.addEventListener('click', (e) => openExternal(e as never));
  document.body.append(a);
  const notCancelled = fireEvent.click(a);
  a.remove();
  return notCancelled;
};

describe('openExternal', () => {
  afterEach(() => {
    // biome-ignore lint/suspicious/noDocumentCookie: jsdom has no Cookie Store API
    document.cookie = 'wickframe_shell=; max-age=0';
    vi.restoreAllMocks();
  });

  it('leaves the link to the browser outside the desktop app', () => {
    const fetch = vi.spyOn(globalThis, 'fetch');
    expect(click()).toBe(true);
    expect(fetch).not.toHaveBeenCalled();
  });

  it('asks the desktop app to open the link in the system browser', () => {
    // biome-ignore lint/suspicious/noDocumentCookie: jsdom has no Cookie Store API
    document.cookie = 'wickframe_shell=desktop';
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(new Response(null, { status: 204 }));
    expect(click()).toBe(false);
    expect(fetch).toHaveBeenCalledWith(
      `/desktop/open?url=${encodeURIComponent('https://example.test/terms?a=1')}`,
      {
        method: 'POST',
      },
    );
  });
});
