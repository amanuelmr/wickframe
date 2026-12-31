// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useState } from 'react';
import {
  type AlertBody,
  type Delivery,
  deleteAlert,
  getListAlertsQueryKey,
  pauseAlert,
  resumeAlert,
  retryDelivery,
  useGetDelivery,
  useListAlertEvents,
  useListAlerts,
  useListDeliveries,
  useListIndicators,
} from '../../api/generated/wickframe';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { problemText } from '../auth/problem';
import { conditionLabel, policyLabels } from './labels';

const statusLabels = { active: 'Active', paused: 'Paused', expired: 'Expired' } as const;

const utc = (ms: number | string) =>
  `${new Date(ms).toISOString().slice(0, 16).replace('T', ' ')} UTC`;

/** Lists the user's alerts, to pause, resume and delete them and read their history. */
export function AlertsScreen() {
  const qc = useQueryClient();
  const alerts = useListAlerts({ pageSize: 200 });
  const catalogue = useListIndicators().data?.indicators;
  const [notice, setNotice] = useState('');
  const [open, setOpen] = useState('');
  const run = async (f: () => Promise<unknown>) => {
    setNotice('');
    try {
      await f();
    } catch (err) {
      setNotice(problemText(err));
    } finally {
      await qc.invalidateQueries({ queryKey: getListAlertsQueryKey() });
    }
  };
  const items = alerts.data?.items ?? [];
  return (
    <section className="flex max-w-4xl flex-col gap-3">
      <h1 className="text-lg font-medium">Alerts</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      <p className="text-sm text-muted-foreground">
        The server evaluates alerts on every update, whether or not a browser is open. Make one from
        the chart. A firing on a bar recovered after an outage is marked late. Alerts can also
        notify your{' '}
        <Link to="/settings/notifications" className="underline">
          notification channels
        </Link>
        .
      </p>
      {(alerts.isError || notice) && (
        <p role="alert" className="font-medium">
          {notice || problemText(alerts.error)}
        </p>
      )}
      {alerts.isSuccess && items.length === 0 && <p className="text-sm">No alerts yet.</p>}
      <ul className="divide-y divide-border">
        {items.map((a: AlertBody) => (
          <li key={a.id} className="flex flex-col gap-1 py-2">
            <div className="flex flex-wrap items-baseline gap-x-3 text-sm">
              <span className="font-medium">{a.name}</span>
              <span>
                {a.instrument} {a.tf}
              </span>
              <span>{conditionLabel(a.condition, catalogue)}</span>
              <span className="text-muted-foreground">{policyLabels[a.policy]}</span>
              <span>{statusLabels[a.status]}</span>
              <span className="ml-auto flex gap-2">
                {a.status === 'active' ? (
                  <button
                    type="button"
                    aria-label={`Pause ${a.name}`}
                    onClick={() => void run(() => pauseAlert(a.id))}
                  >
                    Pause
                  </button>
                ) : (
                  a.status === 'paused' && (
                    <button
                      type="button"
                      aria-label={`Resume ${a.name}`}
                      onClick={() => void run(() => resumeAlert(a.id))}
                    >
                      Resume
                    </button>
                  )
                )}
                <button
                  type="button"
                  aria-expanded={open === a.id}
                  aria-label={`History of ${a.name}`}
                  onClick={() => setOpen(open === a.id ? '' : a.id)}
                >
                  History
                </button>
                <button
                  type="button"
                  aria-label={`Delete ${a.name}`}
                  onClick={() => void run(() => deleteAlert(a.id))}
                >
                  Delete
                </button>
              </span>
            </div>
            {open === a.id && (
              <>
                <History id={a.id} />
                <Deliveries alert={a.id} />
              </>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}

function History({ id }: { id: string }) {
  const events = useListAlertEvents(id, { pageSize: 50 });
  if (events.isError) return <p role="alert">{problemText(events.error)}</p>;
  const items = events.data?.items;
  if (!items) return null;
  if (items.length === 0)
    return <p className="text-sm text-muted-foreground">It has not fired yet.</p>;
  return (
    <ScrollRegion label="Firings">
      <table className="w-full text-left text-sm">
        <thead className="border-b border-border text-muted-foreground">
          <tr>
            <th className="py-1 font-normal">Bar</th>
            <th className="py-1 font-normal">Fired</th>
            <th className="py-1 font-normal">Value</th>
            <th className="py-1 font-normal">
              <span className="sr-only">Late</span>
            </th>
          </tr>
        </thead>
        <tbody className="divide-y divide-border">
          {items.map((e) => (
            <tr key={e.id}>
              <td className="py-1 tabular-nums">{utc(e.barT)}</td>
              <td className="py-1 tabular-nums">{utc(e.firedAt)}</td>
              <td className="py-1 tabular-nums">{e.values.a ?? '—'}</td>
              <td className="py-1">
                {e.late && <span title="On a bar recovered after an outage">Late</span>}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </ScrollRegion>
  );
}

const deliveryLabels = { pending: 'Pending', delivered: 'Delivered', failed: 'Failed' } as const;

/** The alert's deliveries to its channels, to read their attempts and retry a failed one. */
function Deliveries({ alert }: { alert: string }) {
  const qc = useQueryClient();
  const deliveries = useListDeliveries(
    { alert, pageSize: 50 },
    { query: { refetchInterval: 5_000 } },
  );
  const [open, setOpen] = useState('');
  const [notice, setNotice] = useState('');
  if (deliveries.isError) return <p role="alert">{problemText(deliveries.error)}</p>;
  const items = deliveries.data?.items;
  if (!items?.length) return null;
  const retry = async (d: Delivery) => {
    setNotice('');
    try {
      await retryDelivery(d.id);
    } catch (err) {
      setNotice(problemText(err));
    }
    await qc.invalidateQueries({ queryKey: deliveries.queryKey });
  };
  return (
    <ScrollRegion label="Deliveries">
      <table className="w-full text-left text-sm">
        <caption className="py-1 text-left text-muted-foreground">Notifications</caption>
        <thead className="border-b border-border text-muted-foreground">
          <tr>
            <th className="py-1 font-normal">Made</th>
            <th className="py-1 font-normal">Channel</th>
            <th className="py-1 font-normal">Status</th>
            <th className="py-1 font-normal">Attempts</th>
            <th className="py-1 font-normal">Last error</th>
            <th className="py-1 font-normal">
              <span className="sr-only">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody className="divide-y divide-border">
          {items.map((d) => (
            <DeliveryRow
              key={d.id}
              delivery={d}
              open={open === d.id}
              onToggle={() => setOpen(open === d.id ? '' : d.id)}
              onRetry={() => void retry(d)}
            />
          ))}
          {notice && (
            <tr>
              <td colSpan={6} role="alert" className="font-medium">
                {notice}
              </td>
            </tr>
          )}
        </tbody>
      </table>
    </ScrollRegion>
  );
}

function DeliveryRow({
  delivery: d,
  open,
  onToggle,
  onRetry,
}: {
  delivery: Delivery;
  open: boolean;
  onToggle: () => void;
  onRetry: () => void;
}) {
  const channel = d.channelName ?? 'A deleted channel';
  return (
    <>
      <tr>
        <td className="py-1 tabular-nums">{utc(d.createdAt)}</td>
        <td>{channel}</td>
        <td>
          {deliveryLabels[d.status]}
          {d.status === 'pending' && d.nextAt && d.attempts > 0 && (
            <span className="text-muted-foreground">, next try {utc(d.nextAt)}</span>
          )}
        </td>
        <td className="tabular-nums">{d.attempts}</td>
        <td className="max-w-xs break-words text-muted-foreground">{d.lastError}</td>
        <td className="whitespace-nowrap text-right">
          <span className="flex justify-end gap-2">
            <button
              type="button"
              aria-expanded={open}
              aria-label={`Attempts to ${channel}`}
              onClick={onToggle}
            >
              Attempts
            </button>
            {d.status === 'failed' && (
              <button type="button" aria-label={`Retry to ${channel}`} onClick={onRetry}>
                Retry
              </button>
            )}
          </span>
        </td>
      </tr>
      {open && (
        <tr>
          <td colSpan={6}>
            <Attempts id={d.id} />
          </td>
        </tr>
      )}
    </>
  );
}

function Attempts({ id }: { id: string }) {
  const d = useGetDelivery(id);
  if (d.isError) return <p role="alert">{problemText(d.error)}</p>;
  return (
    <ol className="py-1 pl-4 text-sm">
      {d.data?.history?.map((a) => (
        <li key={a.at} className="tabular-nums">
          {utc(a.at)}:{' '}
          {a.result === 'ok'
            ? 'delivered'
            : a.result === 'retry'
              ? 'will retry'
              : 'failed for good'}
          {a.httpStatus ? `, HTTP ${a.httpStatus}` : ''}, {a.durationMs} ms
          {a.error && <span className="text-muted-foreground"> — {a.error}</span>}
        </li>
      ))}
    </ol>
  );
}
