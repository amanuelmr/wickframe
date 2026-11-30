// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useState } from 'react';
import { useSearchInstruments } from '../../api/generated/wickframe';

const debounceMs = 250;

/** A search box over the instrument catalogue; picking a result calls onSelect with its key. */
export function SymbolSearch({ onSelect }: { onSelect: (key: string) => void }) {
  const [text, setText] = useState('');
  const [query, setQuery] = useState('');
  useEffect(() => {
    const timer = setTimeout(() => setQuery(text.trim()), debounceMs);
    return () => clearTimeout(timer);
  }, [text]);
  const results = useSearchInstruments(
    { query, pageSize: 20 },
    { query: { enabled: query !== '' } },
  );

  return (
    <div className="relative w-64">
      <input
        type="search"
        aria-label="Search symbols"
        placeholder="Search symbols"
        value={text}
        onChange={(e) => setText(e.target.value)}
        className="w-full rounded border px-2 py-1"
      />
      {query !== '' && results.data && (
        <ul
          aria-label="Matching instruments"
          className="absolute z-10 mt-1 max-h-80 w-96 overflow-auto rounded border bg-white text-neutral-900 shadow dark:bg-neutral-900 dark:text-neutral-100"
        >
          {results.data.items.length === 0 && (
            <li className="px-2 py-1 text-neutral-500">No matches</li>
          )}
          {results.data.items.map((in_) => (
            <li key={in_.key}>
              <button
                type="button"
                className="flex w-full justify-between gap-2 px-2 py-1 text-left hover:bg-neutral-100 dark:hover:bg-neutral-800"
                onClick={() => {
                  onSelect(in_.key);
                  setText('');
                  setQuery('');
                }}
              >
                <span>{in_.display}</span>
                <span className="text-neutral-500">
                  {in_.key}
                  {in_.status !== 'active' && ` · ${in_.status}`}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
