// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useState } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  type ConnectorType,
  createSource,
  deleteSource,
  getListSourcesQueryKey,
  type Source,
  testSource,
  updateSource,
  useListConnectors,
  useListSources,
} from '../../api/generated/wickframe';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { freshnessLabel, statusLabel, utcTime } from './labels';
import { SourceForm, type SourceFormValues } from './SourceForm';

const problemText = (err: unknown) =>
  err instanceof ProblemError
    ? err.problem.detail || err.problem.title
    : 'The server could not be reached';

type Run = (f: () => Promise<unknown>) => Promise<boolean>;

/** Lists the data sources with their status, to add, change, test, enable, disable and delete them. */
export function SourcesScreen() {
  const qc = useQueryClient();
  const sources = useListSources({ query: { refetchInterval: 5_000 } }).data?.items;
  const connectors = useListConnectors().data?.items;
  const [adding, setAdding] = useState<ConnectorType>();
  const [notice, setNotice] = useState('');
  const run: Run = async (f) => {
    setNotice('');
    try {
      await f();
      return true;
    } catch (err) {
      setNotice(problemText(err));
      return false;
    } finally {
      await qc.invalidateQueries({ queryKey: getListSourcesQueryKey() });
    }
  };
  const add = async (connector: ConnectorType, v: SourceFormValues) => {
    if (await run(() => createSource({ connector: connector.id, ...v }))) setAdding(undefined);
  };
  return (
    <section className="flex max-w-5xl flex-col gap-3">
      <h1 className="text-lg font-medium">Data sources</h1>
      <div className="flex gap-4 text-sm">
        <Link to="/" className="underline">
          Back to the chart
        </Link>
        <Link to="/settings/import" className="underline">
          Import candles from a file
        </Link>
      </div>
      {notice && (
        <p role="alert" className="font-medium">
          {notice}
        </p>
      )}
      <ScrollRegion label="Sources">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-border text-muted-foreground">
            <tr>
              <th className="py-1 font-normal">Name</th>
              <th className="py-1 font-normal">Connector</th>
              <th className="py-1 font-normal">Status</th>
              <th className="py-1 font-normal">Freshness</th>
              <th className="py-1 font-normal">Enabled</th>
              <th className="py-1 font-normal">Last error</th>
              <th className="py-1 font-normal">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {sources?.map((s) => (
              <Row
                key={s.id}
                source={s}
                connector={connectors?.find((c) => c.id === s.connector)}
                run={run}
              />
            ))}
          </tbody>
        </table>
      </ScrollRegion>
      {adding ? (
        <SourceForm
          connector={adding}
          onSubmit={(v) => void add(adding, v)}
          onCancel={() => setAdding(undefined)}
        />
      ) : (
        <label className="flex items-center gap-2 self-start text-sm">
          Add a source
          <select
            value=""
            onChange={(e) => setAdding(connectors?.find((c) => c.id === e.target.value))}
            className="rounded border border-border bg-background px-2 py-1"
          >
            <option value="" disabled>
              Connector…
            </option>
            {connectors?.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
      )}
    </section>
  );
}

function Row({
  source: s,
  connector,
  run,
}: {
  source: Source;
  connector: ConnectorType | undefined;
  run: Run;
}) {
  const [mode, setMode] = useState<'show' | 'edit' | 'delete'>('show');
  const [inUse, setInUse] = useState('');
  const [test, setTest] = useState('');
  const ifMatch = { headers: { 'If-Match': `"${s.version}"` } };
  const remove = async (force: boolean) => {
    try {
      await deleteSource(s.id, force ? { force } : undefined);
      await run(async () => {});
    } catch (err) {
      if (err instanceof ProblemError && err.problem.status === 409) {
        const uses = (err.problem.errors ?? []).map(
          (e) => `the ${e.location?.slice(0, -1)} “${e.value}”`,
        );
        const who = new Intl.ListFormat('en', { type: 'conjunction' }).format(uses);
        setInUse(
          `${who[0]?.toUpperCase()}${who.slice(1)} use${uses.length === 1 ? 's' : ''} “${s.name}” and will show it as not configured. Delete it anyway?`,
        );
      } else await run(() => Promise.reject(err));
    }
  };
  const runTest = async () => {
    setTest(`Testing ${s.name}…`);
    try {
      const r = await testSource(s.id);
      setTest(
        `Test passed: ${r.instruments} instruments, a bar of ${r.symbol} at ${utcTime(r.candleT)}`,
      );
    } catch (err) {
      setTest(`Test failed: ${problemText(err)}`);
    }
  };
  if (mode === 'edit' && connector)
    return (
      <tr>
        <td colSpan={7} className="py-2">
          <SourceForm
            connector={connector}
            source={s}
            onSubmit={async (v) => {
              if (await run(() => updateSource(s.id, v, ifMatch))) setMode('show');
            }}
            onCancel={() => setMode('show')}
          />
        </td>
      </tr>
    );
  return (
    <>
      <tr>
        <td className="py-2">
          {s.name} <span className="font-mono text-muted-foreground">{s.slug}</span>
        </td>
        <td>{connector?.name ?? s.connector}</td>
        <td>{statusLabel(s.status)}</td>
        <td>
          {freshnessLabel(s.freshness)}
          {s.coverage && `, ${s.coverage}`}
        </td>
        <td>
          <input
            type="checkbox"
            aria-label={`${s.name} enabled`}
            checked={s.enabled}
            onChange={(e) =>
              void run(() => updateSource(s.id, { enabled: e.target.checked }, ifMatch))
            }
            className="accent-accent"
          />
        </td>
        <td className="max-w-xs break-words text-muted-foreground">{s.status.lastError}</td>
        <td className="text-right">
          <span className="flex flex-wrap justify-end gap-x-2">
            <button type="button" aria-label={`Test ${s.name}`} onClick={() => void runTest()}>
              Test
            </button>
            <button
              type="button"
              aria-label={`Edit ${s.name}`}
              disabled={!connector}
              onClick={() => setMode('edit')}
            >
              Edit
            </button>
            <button type="button" aria-label={`Delete ${s.name}`} onClick={() => setMode('delete')}>
              Delete
            </button>
          </span>
        </td>
      </tr>
      {mode === 'delete' && (
        <tr>
          <td colSpan={7} className="pb-2">
            <span className="flex items-center gap-2">
              <span>{inUse || `Delete “${s.name}”? Its candles stay.`}</span>
              <button
                type="button"
                onClick={() => {
                  setInUse('');
                  setMode('show');
                }}
              >
                Cancel
              </button>
              <button type="button" onClick={() => void remove(inUse !== '')}>
                {inUse ? 'Delete anyway' : 'Delete'}
              </button>
            </span>
          </td>
        </tr>
      )}
      <tr>
        <td colSpan={7} role="status" className={test ? 'pb-2' : 'p-0'}>
          {test}
        </td>
      </tr>
    </>
  );
}
