// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { type FormEvent, useState } from 'react';
import {
  createToken,
  getListTokensQueryKey,
  revokeToken,
  type Token,
  useGetSession,
  useListTokens,
} from '../../api/generated/wickframe';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { field, problemText } from './problem';

const scopeLabels = { read: 'Read', write: 'Write', alerts: 'Alerts', admin: 'Admin' } as const;
type Scope = keyof typeof scopeLabels;

const date = (iso?: string) => (iso ? new Date(iso).toISOString().slice(0, 10) : 'Never');

/** Lists the signed-in user's API tokens, to make and revoke them. A new token's secret shows once. */
export function TokensScreen() {
  const qc = useQueryClient();
  const isAdmin = useGetSession().data?.user?.role === 'admin';
  const tokens = useListTokens();
  const [notice, setNotice] = useState('');
  const [secret, setSecret] = useState('');
  const run = async (f: () => Promise<unknown>) => {
    setNotice('');
    try {
      await f();
      return true;
    } catch (err) {
      setNotice(problemText(err));
      return false;
    } finally {
      await qc.invalidateQueries({ queryKey: getListTokensQueryKey() });
    }
  };
  return (
    <section className="flex max-w-3xl flex-col gap-3">
      <h1 className="text-lg font-medium">API tokens</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      <p className="text-sm text-muted-foreground">
        Programs send a token as <code>Authorization: Bearer</code>. It may do what its scopes allow
        and you may do.
      </p>
      {(tokens.isError || notice) && (
        <p role="alert" className="font-medium">
          {notice || problemText(tokens.error)}
        </p>
      )}
      {secret && (
        <div role="status" className="flex flex-col gap-1 rounded border border-border p-3 text-sm">
          <span>Copy the new token now: it is not shown again.</span>
          <code className="break-all font-mono">{secret}</code>
        </div>
      )}
      <ScrollRegion label="API tokens">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-border text-muted-foreground">
            <tr>
              <th className="py-1 font-normal">Name</th>
              <th className="py-1 font-normal">Scopes</th>
              <th className="py-1 font-normal">Expires</th>
              <th className="py-1 font-normal">Last used</th>
              <th className="py-1 font-normal">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {tokens.data?.items.map((t: Token) => (
              <tr key={t.id}>
                <td className="py-1">{t.name}</td>
                <td className="py-1">{t.scopes.join(', ')}</td>
                <td className="py-1">{date(t.expiresAt)}</td>
                <td className="py-1">{t.lastUsedAt ? date(t.lastUsedAt) : 'Not yet'}</td>
                <td className="py-1">
                  <button
                    type="button"
                    aria-label={`Revoke ${t.name}`}
                    onClick={() => void run(() => revokeToken(t.id))}
                  >
                    Revoke
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </ScrollRegion>
      <NewToken
        scopes={isAdmin ? ['read', 'write', 'alerts', 'admin'] : ['read', 'write', 'alerts']}
        onCreate={async (body) => {
          setSecret('');
          return run(async () => setSecret((await createToken(body)).secret));
        }}
      />
    </section>
  );
}

function NewToken({
  scopes,
  onCreate,
}: {
  scopes: Scope[];
  onCreate: (body: { name: string; scopes: Scope[]; expiresAt?: string }) => Promise<boolean>;
}) {
  const [name, setName] = useState('');
  const [chosen, setChosen] = useState<Scope[]>(['read']);
  const [expires, setExpires] = useState('');
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const body = {
      name,
      scopes: chosen,
      ...(expires && { expiresAt: new Date(`${expires}T00:00:00Z`).toISOString() }),
    };
    if (await onCreate(body)) {
      setName('');
      setExpires('');
    }
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-2 rounded border border-border p-3">
      <h2 className="font-medium">Make a token</h2>
      <label className="flex flex-col text-sm">
        Name
        <input
          className={field}
          required
          maxLength={80}
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      <fieldset className="flex gap-3 text-sm">
        <legend>Scopes</legend>
        {scopes.map((s) => (
          <label key={s} className="flex items-center gap-1">
            <input
              type="checkbox"
              className="accent-accent"
              checked={chosen.includes(s)}
              onChange={(e) =>
                setChosen(e.target.checked ? [...chosen, s] : chosen.filter((c) => c !== s))
              }
            />
            {scopeLabels[s]}
          </label>
        ))}
      </fieldset>
      <label className="flex flex-col text-sm">
        Expires on (UTC; empty for never)
        <input
          className={field}
          type="date"
          value={expires}
          onChange={(e) => setExpires(e.target.value)}
        />
      </label>
      <button
        type="submit"
        disabled={chosen.length === 0}
        className="self-start rounded border border-border px-2 py-1"
      >
        Make
      </button>
    </form>
  );
}
