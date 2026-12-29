// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { type FormEvent, useState } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  getListLayoutSharesQueryKey,
  getListWatchlistSharesQueryKey,
  type PutShareInputBodyAccess,
  shareLayout,
  shareWatchlist,
  unshareLayout,
  unshareWatchlist,
  useListLayoutShares,
  useListWatchlistShares,
} from '../../api/generated/wickframe';

const ops = {
  layout: {
    list: useListLayoutShares,
    key: getListLayoutSharesQueryKey,
    share: shareLayout,
    unshare: unshareLayout,
  },
  watchlist: {
    list: useListWatchlistShares,
    key: getListWatchlistSharesQueryKey,
    share: shareWatchlist,
    unshare: unshareWatchlist,
  },
};

const field = 'rounded border border-border bg-background px-2 py-1';

const why = (err: unknown) => {
  if (!(err instanceof ProblemError)) return 'The server could not be reached';
  const e = err.problem.errors?.[0];
  return e?.location === 'body.username'
    ? `Username ${e.message}`
    : err.problem.detail || err.problem.title;
};

/**
 * Who a layout or watchlist is shared with, to share it with another user, change what
 * they may do with it, or stop sharing it, which ends their access at once (FR-USER-05).
 */
export function ShareDialog({
  kind,
  id,
  name,
  onClose,
}: {
  kind: 'layout' | 'watchlist';
  id: string;
  name: string;
  onClose: () => void;
}) {
  const op = ops[kind];
  const qc = useQueryClient();
  const shares = op.list(id).data?.items;
  const [username, setUsername] = useState('');
  const [access, setAccess] = useState<PutShareInputBodyAccess>('read');
  const [error, setError] = useState('');
  const run = async (f: () => Promise<unknown>) => {
    setError('');
    try {
      await f();
      return true;
    } catch (err) {
      setError(why(err));
      return false;
    } finally {
      await qc.invalidateQueries({ queryKey: op.key(id) });
    }
  };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (await run(() => op.share(id, { username: username.trim(), access }))) setUsername('');
  };
  return (
    <section aria-label={`Share ${name}`} className="flex flex-col gap-2">
      <h2 className="font-medium">Share “{name}”</h2>
      {error && (
        <p role="alert" className="text-warning text-sm">
          {error}
        </p>
      )}
      {shares?.length === 0 && <p className="text-sm text-muted-foreground">Shared with no one.</p>}
      <ul aria-label="Shared with" className="flex flex-col gap-1">
        {shares?.map((s) => (
          <li key={s.userId} className="flex items-center gap-2 text-sm">
            <span className="grow truncate">{s.username}</span>
            <select
              aria-label={`What ${s.username} may do`}
              value={s.access}
              onChange={(e) =>
                void run(() =>
                  op.share(id, {
                    username: s.username,
                    access: e.target.value as PutShareInputBodyAccess,
                  }),
                )
              }
              className={field}
            >
              <option value="read">Read only</option>
              <option value="edit">Edit</option>
            </select>
            <button
              type="button"
              aria-label={`Stop sharing with ${s.username}`}
              onClick={() => void run(() => op.unshare(id, s.userId))}
              className="underline"
            >
              Remove
            </button>
          </li>
        ))}
      </ul>
      <form onSubmit={submit} className="flex items-end gap-2">
        <label className="flex grow flex-col text-sm">
          Username
          <input
            required
            maxLength={64}
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            className={field}
          />
        </label>
        <select
          aria-label="What they may do"
          value={access}
          onChange={(e) => setAccess(e.target.value as PutShareInputBodyAccess)}
          className={field}
        >
          <option value="read">Read only</option>
          <option value="edit">Edit</option>
        </select>
        <button type="submit" className="rounded border border-border px-2 py-1">
          Share
        </button>
      </form>
      <button type="button" onClick={onClose} className="self-end rounded px-2 py-1 text-sm">
        Done
      </button>
    </section>
  );
}
