// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useState } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  createWatchlist,
  deleteWatchlist,
  getListWatchlistsQueryKey,
  updateWatchlist,
  useListWatchlists,
  type WatchlistSummary,
} from '../../api/generated/wickframe';

const problemText = (err: unknown) =>
  err instanceof ProblemError
    ? err.problem.detail || err.problem.title
    : 'The server could not be reached';

/** Lists the user's watchlists to create, rename and delete them. */
export function WatchlistManager() {
  const qc = useQueryClient();
  const list = useListWatchlists({ pageSize: 500 }).data?.items;
  const [name, setName] = useState('');
  const [notice, setNotice] = useState('');
  const run = async (f: () => Promise<unknown>) => {
    setNotice('');
    try {
      await f();
      return true;
    } catch (err) {
      setNotice(problemText(err));
      return false;
    } finally {
      await qc.invalidateQueries({ queryKey: getListWatchlistsQueryKey().slice(0, 1) });
    }
  };
  return (
    <section className="flex max-w-xl flex-col gap-3">
      <h1 className="text-lg font-medium">Watchlists</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      {notice && (
        <p role="alert" className="text-down">
          {notice}
        </p>
      )}
      <ul className="flex flex-col divide-y divide-border border-y border-border">
        {list?.map((w) => (
          <Item key={w.id} w={w} run={run} />
        ))}
      </ul>
      <form
        className="flex gap-2"
        onSubmit={async (e) => {
          e.preventDefault();
          if (
            await run(() =>
              createWatchlist({ id: crypto.randomUUID(), name: name.trim(), sections: [] }),
            )
          )
            setName('');
        }}
      >
        <input
          aria-label="New watchlist name"
          value={name}
          maxLength={80}
          onChange={(e) => setName(e.target.value)}
          className="flex-1 rounded border border-border bg-background px-2 py-1"
        />
        <button
          type="submit"
          disabled={!name.trim()}
          className="rounded border border-border px-2 py-1"
        >
          Create
        </button>
      </form>
    </section>
  );
}

function Item({
  w,
  run,
}: {
  w: WatchlistSummary;
  run: (f: () => Promise<unknown>) => Promise<boolean>;
}) {
  const [mode, setMode] = useState<'show' | 'rename' | 'delete'>('show');
  const [name, setName] = useState(w.name);
  const ifMatch = { headers: { 'If-Match': `"${w.version}"` } };
  if (mode === 'rename')
    return (
      <li className="py-2">
        <form
          className="flex gap-2"
          onSubmit={async (e) => {
            e.preventDefault();
            if (await run(() => updateWatchlist(w.id, { name: name.trim() }, ifMatch)))
              setMode('show');
          }}
        >
          <input
            aria-label={`New name for ${w.name}`}
            // biome-ignore lint/a11y/noAutofocus: the form opens for this input
            autoFocus
            value={name}
            maxLength={80}
            onChange={(e) => setName(e.target.value)}
            className="flex-1 rounded border border-border bg-background px-2 py-1"
          />
          <button type="submit">Save</button>
          <button type="button" onClick={() => setMode('show')}>
            Cancel
          </button>
        </form>
      </li>
    );
  return (
    <li className="flex items-center gap-2 py-2">
      {mode === 'delete' ? (
        <>
          <span className="flex-1">
            Delete “{w.name}” and its {w.items} instruments?
          </span>
          <button type="button" onClick={() => setMode('show')}>
            Cancel
          </button>
          <button type="button" onClick={() => void run(() => deleteWatchlist(w.id))}>
            Delete
          </button>
        </>
      ) : (
        <>
          <span className="flex-1">{w.name}</span>
          <span className="text-sm text-muted-foreground tabular-nums">{w.items} instruments</span>
          <button type="button" aria-label={`Rename ${w.name}`} onClick={() => setMode('rename')}>
            Rename
          </button>
          <button type="button" aria-label={`Delete ${w.name}`} onClick={() => setMode('delete')}>
            Delete
          </button>
        </>
      )}
    </li>
  );
}
