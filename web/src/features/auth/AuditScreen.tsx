// SPDX-License-Identifier: AGPL-3.0-only

import { useInfiniteQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { listAudit } from '../../api/generated/wickframe';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { problemText } from './problem';

/** The security audit log, newest first, for an admin. */
export function AuditScreen() {
  const log = useInfiniteQuery({
    queryKey: ['audit'],
    queryFn: ({ pageParam }) =>
      listAudit({ pageSize: 50, ...(pageParam && { pageToken: pageParam }) }),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextPageToken,
  });
  const entries = log.data?.pages.flatMap((p) => p.items) ?? [];
  return (
    <section className="flex max-w-5xl flex-col gap-3">
      <h1 className="text-lg font-medium">Audit log</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      {log.isError && (
        <p role="alert" className="font-medium">
          {problemText(log.error)}
        </p>
      )}
      <ScrollRegion label="Audit log">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-border text-muted-foreground">
            <tr>
              <th className="py-1 font-normal">Time (UTC)</th>
              <th className="py-1 font-normal">Action</th>
              <th className="py-1 font-normal">Outcome</th>
              <th className="py-1 font-normal">Actor</th>
              <th className="py-1 font-normal">Target</th>
              <th className="py-1 font-normal">Address</th>
              <th className="py-1 font-normal">Detail</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {entries.map((e) => (
              <tr key={e.id}>
                <td className="py-1 font-mono">{e.at.replace('T', ' ').slice(0, 19)}</td>
                <td className="py-1">{e.action.replaceAll('_', ' ')}</td>
                <td className="py-1">{e.outcome}</td>
                <td className="py-1 font-mono">{e.actor ?? ''}</td>
                <td className="py-1 font-mono">{e.target}</td>
                <td className="py-1 font-mono">{e.ip}</td>
                <td className="py-1">
                  {Object.entries(e.detail)
                    .map(([k, v]) => `${k}: ${v}`)
                    .join(', ')}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </ScrollRegion>
      {log.hasNextPage && (
        <button
          type="button"
          className="self-start rounded border border-border px-2 py-1"
          onClick={() => void log.fetchNextPage()}
        >
          Older
        </button>
      )}
    </section>
  );
}
