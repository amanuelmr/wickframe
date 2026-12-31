// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useState } from 'react';
import {
  type Channel,
  type ChannelKind,
  createChannel,
  deleteChannel,
  getListChannelsQueryKey,
  testChannel,
  updateChannel,
  useListChannelKinds,
  useListChannels,
} from '../../api/generated/wickframe';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { field, problemText } from '../auth/problem';
import { ChannelForm, type ChannelFormValues } from './ChannelForm';
import { kindLabels } from './labels';

type Run = (f: () => Promise<unknown>) => Promise<boolean>;

/** Lists the notification channels, to add, change, test and delete them. */
export function ChannelsScreen() {
  const qc = useQueryClient();
  const channels = useListChannels().data?.items;
  const kinds = useListChannelKinds().data?.items;
  const [adding, setAdding] = useState<ChannelKind>();
  const [notice, setNotice] = useState('');
  const [secret, setSecret] = useState('');
  const run: Run = async (f) => {
    setNotice('');
    try {
      await f();
      return true;
    } catch (err) {
      setNotice(problemText(err));
      return false;
    } finally {
      await qc.invalidateQueries({ queryKey: getListChannelsQueryKey() });
    }
  };
  const add = async (kind: ChannelKind, v: ChannelFormValues) => {
    const ok = await run(async () => {
      const c = await createChannel({ kind: kind.kind, ...v });
      setSecret(c.signingSecret ?? '');
    });
    if (ok) setAdding(undefined);
  };
  return (
    <section className="flex max-w-5xl flex-col gap-3">
      <h1 className="text-lg font-medium">Notifications</h1>
      <Link to="/alerts" className="self-start text-sm underline">
        Back to the alerts
      </Link>
      <p className="text-sm text-muted-foreground">
        Channels an alert notifies when it fires, besides this app. Secrets are never shown again
        once saved.
      </p>
      {notice && (
        <p role="alert" className="font-medium">
          {notice}
        </p>
      )}
      {secret && (
        <div role="status" className="flex flex-wrap items-center gap-2 rounded border p-2 text-sm">
          <span>The webhook's signing secret, shown only now:</span>
          <input
            readOnly
            aria-label="Signing secret"
            value={secret}
            className={`${field} font-mono`}
          />
          <button type="button" onClick={() => void navigator.clipboard.writeText(secret)}>
            Copy
          </button>
          <button type="button" onClick={() => setSecret('')}>
            Done
          </button>
        </div>
      )}
      <ScrollRegion label="Channels">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-border text-muted-foreground">
            <tr>
              <th className="py-1 font-normal">Name</th>
              <th className="py-1 font-normal">Kind</th>
              <th className="py-1 font-normal">Enabled</th>
              <th className="py-1 font-normal">Secrets set</th>
              <th className="py-1 font-normal">Problem</th>
              <th className="py-1 font-normal">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {channels?.map((c) => (
              <Row key={c.id} channel={c} kind={kinds?.find((k) => k.kind === c.kind)} run={run} />
            ))}
          </tbody>
        </table>
      </ScrollRegion>
      {channels?.length === 0 && <p className="text-sm">No channels yet.</p>}
      {adding ? (
        <ChannelForm
          kind={adding}
          onSubmit={(v) => void add(adding, v)}
          onCancel={() => setAdding(undefined)}
        />
      ) : (
        <label className="flex items-center gap-2 self-start text-sm">
          Add a channel
          <select
            value=""
            onChange={(e) => setAdding(kinds?.find((k) => k.kind === e.target.value))}
            className={field}
          >
            <option value="" disabled>
              Kind…
            </option>
            {kinds?.map((k) => (
              <option key={k.kind} value={k.kind}>
                {kindLabels[k.kind]}
              </option>
            ))}
          </select>
        </label>
      )}
    </section>
  );
}

function Row({
  channel: c,
  kind,
  run,
}: {
  channel: Channel;
  kind: ChannelKind | undefined;
  run: Run;
}) {
  const [mode, setMode] = useState<'show' | 'edit' | 'delete'>('show');
  const [test, setTest] = useState('');
  const ifMatch = { headers: { 'If-Match': `"${c.version}"` } };
  const runTest = async () => {
    setTest(`Sending a test to ${c.name}…`);
    try {
      const r = await testChannel(c.id);
      setTest(r.ok ? 'Test sent' : `Test failed: ${r.error}`);
    } catch (err) {
      setTest(`Test failed: ${problemText(err)}`);
    }
  };
  if (mode === 'edit' && kind)
    return (
      <tr>
        <td colSpan={6} className="py-2">
          <ChannelForm
            kind={kind}
            channel={c}
            onSubmit={async (v) => {
              if (await run(() => updateChannel(c.id, v, ifMatch))) setMode('show');
            }}
            onCancel={() => setMode('show')}
          />
        </td>
      </tr>
    );
  return (
    <>
      <tr>
        <td className="py-2">{c.name}</td>
        <td>{kindLabels[c.kind]}</td>
        <td>
          <input
            type="checkbox"
            aria-label={`${c.name} enabled`}
            checked={c.enabled}
            onChange={(e) =>
              void run(() => updateChannel(c.id, { enabled: e.target.checked }, ifMatch))
            }
            className="accent-accent"
          />
        </td>
        <td className="text-muted-foreground">{c.secrets.join(', ') || '—'}</td>
        <td className="max-w-xs break-words font-medium">{c.problem}</td>
        <td className="whitespace-nowrap text-right">
          <span className="flex justify-end gap-2">
            <button type="button" aria-label={`Test ${c.name}`} onClick={() => void runTest()}>
              Send test
            </button>
            <button
              type="button"
              aria-label={`Edit ${c.name}`}
              disabled={!kind}
              onClick={() => setMode('edit')}
            >
              Edit
            </button>
            <button type="button" aria-label={`Delete ${c.name}`} onClick={() => setMode('delete')}>
              Delete
            </button>
          </span>
        </td>
      </tr>
      {mode === 'delete' && (
        <tr>
          <td colSpan={6} className="pb-2">
            <span className="flex items-center gap-2">
              <span>Delete “{c.name}”? Alerts stop notifying it.</span>
              <button type="button" onClick={() => setMode('show')}>
                Cancel
              </button>
              <button type="button" onClick={() => void run(() => deleteChannel(c.id))}>
                Delete
              </button>
            </span>
          </td>
        </tr>
      )}
      <tr>
        <td colSpan={6} role="status" className={test ? 'pb-2' : 'p-0'}>
          {test}
        </td>
      </tr>
    </>
  );
}
