// SPDX-License-Identifier: AGPL-3.0-only

/** What a chart shows instead of bars: the server's refusal, or that it cannot connect. */
export type Notice = { kind: 'error'; message: string } | { kind: 'unreachable' };

export function ChartNotice({ notice, onRetry }: { notice: Notice; onRetry: () => void }) {
  return (
    <div
      role="alert"
      className="absolute inset-0 z-10 flex flex-col items-center justify-center gap-2 bg-white/80 text-neutral-900 dark:bg-neutral-900/80 dark:text-neutral-100"
    >
      {notice.kind === 'error' ? (
        <p>{notice.message}</p>
      ) : (
        <>
          <p>Cannot connect to the server.</p>
          <button type="button" onClick={onRetry} className="rounded border px-3 py-1">
            Retry
          </button>
        </>
      )}
    </div>
  );
}
