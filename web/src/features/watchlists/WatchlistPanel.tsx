// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { type DragEvent, type KeyboardEvent, useEffect, useRef, useState } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  getGetWatchlistQueryKey,
  type Source,
  setWatchlistItems,
  useGetInstrument,
  useGetWatchlist,
  useListShared,
  useListSources,
  useListWatchlists,
  type Watchlist,
  type WatchlistConflict,
  type WatchlistSection,
} from '../../api/generated/wickframe';
import { decimalsFromTick, formatChange, formatPercent, formatPrice } from '../../lib/format';
import { useSetting } from '../../lib/settings';
import { sourceState } from '../../realtime/candles';
import { SymbolSearch } from '../chart/SymbolSearch';
import { staleAfter, staleLabels, staleness } from '../chart/staleness';
import { freshnessOf, sourceConfigured } from '../sources';
import {
  addRow,
  addSection,
  deleteSection,
  type Line,
  lines,
  moveRow,
  moveSection,
  removeRow,
  renameSection,
  stepRow,
} from './edit';
import { useSocket, useSummary, VisibleSummaries } from './summaries';

/** A side panel listing a watchlist's instruments with their last price and change today. */
export function WatchlistPanel({
  symbol,
  onPick,
}: {
  symbol: string;
  onPick: (key: string) => void;
}) {
  const [chosen, choose] = useSetting('wickframe.watchlist', '');
  const list = useListWatchlists({ pageSize: 500 }).data?.items;
  const shared = useListShared().data?.items.filter((i) => i.kind === 'watchlist');
  const id =
    list?.some((w) => w.id === chosen) || shared?.some((w) => w.id === chosen)
      ? chosen
      : list?.[0]?.id;
  return (
    <aside
      aria-label="Watchlist"
      className="flex w-80 shrink-0 flex-col gap-2 border-l border-border pl-3"
    >
      <div className="flex items-center gap-2">
        <select
          aria-label="Watchlist shown"
          value={id ?? ''}
          onChange={(e) => choose(e.target.value)}
          className="min-w-0 flex-1 rounded border border-border bg-background px-2 py-1"
        >
          {list?.map((w) => (
            <option key={w.id} value={w.id}>
              {w.name}
            </option>
          ))}
          {shared !== undefined && shared.length > 0 && (
            <optgroup label="Shared with me">
              {shared.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name} ({w.owner})
                </option>
              ))}
            </optgroup>
          )}
        </select>
        <Link to="/watchlists" className="text-sm underline">
          Manage
        </Link>
      </div>
      {id ? (
        <Rows key={id} id={id} symbol={symbol} onPick={onPick} />
      ) : (
        list && (
          <p className="text-sm">
            No watchlists. <Link to="/watchlists">Create one</Link>
          </p>
        )
      )}
    </aside>
  );
}

const small =
  'rounded-md border border-border px-1.5 py-0.5 text-xs hover:bg-surface-raised focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2';

const problemText = (err: unknown) =>
  err instanceof ProblemError
    ? err.problem.detail || err.problem.title
    : 'The server could not be reached';

function Rows({
  id,
  symbol,
  onPick,
}: {
  id: string;
  symbol: string;
  onPick: (key: string) => void;
}) {
  const key = getGetWatchlistQueryKey(id);
  const qc = useQueryClient();
  const w = useGetWatchlist(id).data;
  const sources = useListSources().data?.items;
  const [notice, setNotice] = useState('');
  const [said, say] = useState('');
  const [adding, setAdding] = useState(false);
  const [renaming, setRenaming] = useState<number>();
  const [deleting, setDeleting] = useState<number>();
  const now = useNow(5_000);
  const [visible, setVisible] = useState<VisibleSummaries>();
  useEffect(() => {
    const v = new VisibleSummaries(null);
    setVisible(v);
    return () => v.dispose();
  }, []);
  // The watchlist as the server last stored it, which changes are saved on top of.
  const server = useRef<Watchlist | undefined>(undefined);
  const pending = useRef(0);
  const queue = useRef(Promise.resolve());
  useEffect(() => {
    if (pending.current === 0) server.current = w;
  }, [w]);
  const elements = useRef(new Map<string, HTMLElement>());
  const focus = useRef('');
  const dragged = useRef<Line | undefined>(undefined);
  useEffect(() => {
    if (!focus.current) return;
    elements.current.get(focus.current)?.focus();
    focus.current = '';
  });

  if (!w) return null;
  const sections = w.sections;
  const shown = lines(sections);

  const readOnly = () => {
    if (w.access === 'read') setNotice('This watchlist is shared with you read only');
    return w.access === 'read';
  };

  /** Shows f's change at once and saves it, on top of the stored watchlist if it changed elsewhere. */
  const change = (f: (s: WatchlistSection[]) => WatchlistSection[]) => {
    if (readOnly()) return;
    setNotice('');
    const current = qc.getQueryData<Watchlist>(key);
    if (!current) return;
    qc.setQueryData<Watchlist>(key, { ...current, sections: f(current.sections) });
    pending.current++;
    queue.current = queue.current.then(async () => {
      let base = server.current ?? current;
      try {
        for (let attempt = 0; ; attempt++) {
          try {
            base = await setWatchlistItems(
              id,
              { sections: f(base.sections) },
              { headers: { 'If-Match': `"${base.version}"` } },
            );
            server.current = base;
            break;
          } catch (err) {
            if (attempt > 0 || !(err instanceof ProblemError) || err.problem.status !== 412)
              throw err;
            base = (err.problem as unknown as WatchlistConflict).watchlist;
          }
        }
        if (pending.current === 1) qc.setQueryData(key, base);
      } catch (err) {
        setNotice(`Not saved: ${problemText(err)}`);
        server.current = undefined;
        await qc.invalidateQueries({ queryKey: key });
      } finally {
        pending.current--;
      }
    });
  };

  const sectionName = (s: number) => (s === 0 ? 'the list' : sections[s]?.name);
  const lineID = (l: Line) =>
    l.kind === 'row' ? `row ${l.section} ${l.key}` : `header ${l.section}`;
  const step = (l: Line, by: -1 | 1) => {
    if (readOnly()) return;
    if (l.kind === 'header') {
      const to = l.section + by;
      if (to < 1 || to >= sections.length) return;
      change((s) => moveSection(s, l.section, to));
      focus.current = `header ${to}`;
      say(`Moved section ${l.name} to position ${to} of ${sections.length - 1}`);
      return;
    }
    const moved = stepRow(sections, l, by);
    if (!moved) return;
    change((s) => stepRow(s, l, by)?.sections ?? s);
    focus.current = `row ${moved.section} ${l.key}`;
    const n = moved.sections[moved.section]?.items.length ?? 0;
    say(`Moved ${l.key} to position ${moved.index + 1} of ${n} in ${sectionName(moved.section)}`);
  };
  const keys = (l: Line) => (e: KeyboardEvent) => {
    if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return;
    e.preventDefault();
    step(l, e.key === 'ArrowUp' ? -1 : 1);
  };
  const drag = (l: Line) => ({
    draggable: true,
    onDragStart: (e: DragEvent) => {
      dragged.current = l;
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData('text/plain', l.kind === 'row' ? l.key : l.name);
    },
    onDragOver: (e: DragEvent) => {
      if (dragged.current) e.preventDefault();
    },
    onDrop: (e: DragEvent) => {
      e.preventDefault();
      const from = dragged.current;
      dragged.current = undefined;
      if (!from) return;
      if (from.kind === 'header') {
        if (l.section > 0) change((s) => moveSection(s, from.section, l.section));
      } else {
        const to =
          l.kind === 'row'
            ? { section: l.section, index: l.index }
            : { section: l.section, index: 0 };
        change((s) => moveRow(s, from, to));
      }
    },
    onDragEnd: () => {
      dragged.current = undefined;
    },
  });
  const configured = (k: string) => (sources ? sourceConfigured(sources, k) : false);

  return (
    <div className="flex min-h-0 flex-col gap-2">
      <SymbolSearch onSelect={(k) => change((s) => addRow(s, k))} />
      <p aria-live="polite" className="sr-only">
        {said}
      </p>
      {notice && (
        <p role="alert" className="text-sm text-down">
          {notice}
        </p>
      )}
      <ul aria-label={w.name} className="flex max-h-[70vh] flex-col overflow-y-auto pr-2">
        {shown.map((l) =>
          l.kind === 'header' ? (
            <li
              key={lineID(l)}
              className="mt-2 flex items-center gap-1 border-b border-border py-1"
            >
              {renaming === l.section ? (
                <NameForm
                  label="Section name"
                  initial={l.name}
                  onDone={(name) => {
                    setRenaming(undefined);
                    if (name) change((s) => renameSection(s, l.section, name));
                  }}
                />
              ) : deleting === l.section ? (
                <span className="flex flex-1 items-center gap-1 text-sm">
                  Delete “{l.name}” and its {sections[l.section]?.items.length ?? 0} rows?
                  <button type="button" className={small} onClick={() => setDeleting(undefined)}>
                    Cancel
                  </button>
                  <button
                    type="button"
                    className={small}
                    onClick={() => {
                      setDeleting(undefined);
                      change((s) => deleteSection(s, l.section));
                    }}
                  >
                    Delete
                  </button>
                </span>
              ) : (
                <>
                  <button
                    type="button"
                    ref={(el) => register(elements.current, lineID(l), el)}
                    onKeyDown={keys(l)}
                    aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown"
                    className="flex-1 text-left font-medium"
                    {...drag(l)}
                  >
                    {l.name}
                  </button>
                  <button
                    type="button"
                    className={small}
                    aria-label={`Rename section ${l.name}`}
                    onClick={() => setRenaming(l.section)}
                  >
                    Rename
                  </button>
                  <button
                    type="button"
                    className={small}
                    aria-label={`Delete section ${l.name}`}
                    onClick={() => setDeleting(l.section)}
                  >
                    Delete
                  </button>
                </>
              )}
            </li>
          ) : (
            <li key={lineID(l)} className="flex items-center">
              <Row
                instrument={l.key}
                current={l.key === symbol}
                source={sources?.find((s) => s.slug === l.key.slice(0, l.key.indexOf(':')))}
                configured={configured(l.key)}
                now={now}
                rowRef={(el) => {
                  register(elements.current, lineID(l), el);
                  return el && configured(l.key) ? visible?.watch(el, l.key) : undefined;
                }}
                onPick={() => onPick(l.key)}
                onKeyDown={keys(l)}
                drag={drag(l)}
              />
              <button
                type="button"
                aria-label={`Remove ${l.key}`}
                className="min-h-6 min-w-6 px-1 text-muted-foreground"
                onClick={() => change((s) => removeRow(s, l.section, l.index))}
              >
                ×
              </button>
            </li>
          ),
        )}
      </ul>
      {adding ? (
        <NameForm
          label="New section name"
          initial=""
          onDone={(name) => {
            setAdding(false);
            if (name) change((s) => addSection(s, name));
          }}
        />
      ) : (
        <button type="button" className="self-start text-sm" onClick={() => setAdding(true)}>
          Add section
        </button>
      )}
    </div>
  );
}

function register(map: Map<string, HTMLElement>, id: string, el: HTMLElement | null) {
  if (el) map.set(id, el);
  else map.delete(id);
}

function useNow(everyMs: number): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), everyMs);
    return () => clearInterval(timer);
  }, [everyMs]);
  return now;
}

function NameForm({
  label,
  initial,
  onDone,
}: {
  label: string;
  initial: string;
  onDone: (name: string) => void;
}) {
  const [name, setName] = useState(initial);
  return (
    <form
      className="flex flex-1 gap-1"
      onSubmit={(e) => {
        e.preventDefault();
        onDone(name.trim());
      }}
    >
      <input
        aria-label={label}
        // biome-ignore lint/a11y/noAutofocus: the form opens for this input
        autoFocus
        value={name}
        maxLength={80}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => e.key === 'Escape' && onDone('')}
        className="min-w-0 flex-1 rounded border border-border bg-background px-1"
      />
      <button type="submit" className="text-sm">
        Save
      </button>
    </form>
  );
}

function Row({
  instrument,
  current,
  source,
  configured,
  now,
  rowRef,
  onPick,
  onKeyDown,
  drag,
}: {
  instrument: string;
  current: boolean;
  source: Source | undefined;
  configured: boolean;
  now: number;
  rowRef: (el: HTMLButtonElement | null) => (() => void) | undefined;
  onPick: () => void;
  onKeyDown: (e: KeyboardEvent) => void;
  drag: object;
}) {
  const summary = useSummary(instrument);
  const socket = useSocket();
  const info = useGetInstrument(instrument, {
    query: { enabled: configured, staleTime: Number.POSITIVE_INFINITY },
  }).data;
  const decimals = info?.tickSize ? decimalsFromTick(info.tickSize) : 2;
  const symbol = instrument.slice(instrument.indexOf(':') + 1);
  const c = summary?.c;
  const o = summary?.o ?? null;
  const why = configured
    ? staleness(
        socket === 'connected' ? 'connected' : 'reconnecting',
        sourceState(summary?.state),
        summary?.t,
        staleAfter('1m', freshnessOf(instrument, source)),
        now,
      )
    : null;
  // Until a live bar arrives, the price is the close of a stored bar.
  const seeded = summary?.seed && lastTrade(summary.t ?? 0, summary.seed);
  const note = why && why !== 'stale' ? staleLabels[why] : seeded || (why && staleLabels[why]);
  const move = c !== undefined && o !== null ? c - o : undefined;
  return (
    <button
      type="button"
      ref={rowRef}
      onClick={onPick}
      aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown"
      onKeyDown={onKeyDown}
      aria-current={current || undefined}
      title={note || undefined}
      className={`grid flex-1 grid-cols-[1fr_auto] gap-x-2 px-2 py-1 text-left tabular-nums hover:bg-surface-raised aria-[current=true]:bg-surface-raised aria-[current=true]:shadow-[inset_2px_0_0_var(--accent)] ${note || !configured ? 'text-muted-foreground' : ''}`}
      {...drag}
    >
      <span className="truncate font-medium">{info?.display ?? symbol}</span>
      <span className="text-right">{c !== undefined ? formatPrice(c, decimals) : '—'}</span>
      <span className="truncate text-xs text-muted-foreground">
        {configured ? instrument.slice(0, instrument.indexOf(':')) : 'source not configured'}
        {note && <span className="sr-only">, {note}</span>}
      </span>
      <span
        title="Change since 00:00 UTC"
        className={`text-right text-xs ${move === undefined || note ? '' : move > 0 ? 'text-up' : move < 0 ? 'text-down' : ''}`}
      >
        {move !== undefined && o
          ? `${formatChange(move, decimals)} ${formatPercent(move / o)}`
          : '—'}
      </span>
    </button>
  );
}

const hhmm = (ms: number) => new Date(ms).toISOString().slice(11, 16);

/** When a stored bar's last trade was: its minute for a 1m bar, else before it closed. */
function lastTrade(t: number, closed: number): string {
  return closed - t === 60_000
    ? `Last trade at ${hhmm(t)} UTC`
    : `Last trade before ${hhmm(closed)} UTC`;
}
