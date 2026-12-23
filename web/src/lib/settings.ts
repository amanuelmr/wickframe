// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback, useState } from 'react';

/** An app setting kept in this browser, such as whether a panel is open. */
export function useSetting(key: string, initial: string): [string, (value: string) => void] {
  const [value, setValue] = useState(() => localStorage.getItem(key) ?? initial);
  const set = useCallback(
    (next: string) => {
      localStorage.setItem(key, next);
      setValue(next);
    },
    [key],
  );
  return [value, set];
}
