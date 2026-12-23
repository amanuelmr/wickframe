// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { type FormEvent, useRef, useState, useSyncExternalStore } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  createLayout,
  deleteLayout,
  getListLayoutsQueryKey,
  useListLayouts,
} from '../../api/generated/wickframe';
import { type LayoutStore, Refused } from './layout-store';
import { forgetLayout } from './stores';

const statusLabels = {
  saved: 'Saved',
  saving: 'Saving…',
  failed: 'Not saved',
  refused: 'Not saved',
};
const button = 'rounded px-2 py-1 hover:bg-background disabled:opacity-50';

/**
 * The current layout's name, with a mark while it has unsaved changes, and a menu to
 * open, save as, rename, make default and delete layouts.
 */
export function LayoutMenu({
  store,
  onOpen,
  flushDrawings,
}: {
  store: LayoutStore;
  onOpen: (id: string) => void;
  /** Saves the layout's drawings, before they are copied or deleted. */
  flushDrawings: () => Promise<void>;
}) {
  const { layout, doc, status } = useSyncExternalStore(store.subscribe, store.get);
  const [open, setOpen] = useState(false);
  const [mode, setMode] = useState<'list' | 'save as' | 'rename' | 'delete'>('list');
  const [error, setError] = useState('');
  const toggle = useRef<HTMLButtonElement>(null);
  const queryClient = useQueryClient();
  const layouts = useListLayouts({ pageSize: 500 }, { query: { enabled: open } }).data?.items;
  const drawings = layouts?.find((l) => l.id === layout.id)?.drawings ?? layout.drawings;
  const unsaved = status !== 'saved';

  const close = () => {
    setOpen(false);
    setMode('list');
    setError('');
    toggle.current?.focus();
  };
  const refresh = () => queryClient.invalidateQueries({ queryKey: getListLayoutsQueryKey() });
  const run = async (f: () => Promise<void>) => {
    setError('');
    try {
      await f();
      await refresh();
      close();
    } catch (err) {
      if (err instanceof Refused || err instanceof ProblemError) setError(err.message);
      else throw err;
    }
  };
  const named = (f: (name: string) => Promise<void>) => (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    void run(() => f(String(new FormData(e.currentTarget).get('name'))));
  };

  return (
    <div className="relative flex items-center gap-2">
      <button
        ref={toggle}
        type="button"
        aria-expanded={open}
        aria-haspopup="dialog"
        onClick={() => (open ? close() : setOpen(true))}
        className="flex max-w-56 items-center gap-1 rounded border px-2 py-1"
      >
        <span className="truncate">{layout.name}</span>
        {unsaved && (
          <span title="Unsaved changes">
            <span aria-hidden="true">•</span>
            <span className="sr-only">Unsaved changes</span>
          </span>
        )}
        <span aria-hidden="true">▾</span>
      </button>
      <span
        role="status"
        className={
          status === 'failed' || status === 'refused'
            ? 'text-warning text-xs'
            : 'text-muted-foreground text-xs'
        }
      >
        {statusLabels[status]}
      </span>
      {open && (
        <dialog
          open
          aria-label="Layouts"
          onKeyDown={(e) => {
            if (e.key === 'Escape') close();
          }}
          className="absolute top-full left-0 z-30 m-0 mt-1 flex w-72 flex-col gap-2 rounded border bg-surface p-2 text-foreground shadow"
        >
          {mode === 'list' && (
            <>
              <ul aria-label="Layouts" className="flex max-h-64 flex-col overflow-auto">
                {(layouts ?? [layout]).map((l, i) => (
                  <li key={l.id}>
                    <button
                      type="button"
                      // biome-ignore lint/a11y/noAutofocus: focus moves into the menu it opens.
                      autoFocus={i === 0}
                      aria-current={l.id === layout.id ? 'true' : undefined}
                      onClick={() => {
                        close();
                        if (l.id !== layout.id) void store.flush().then(() => onOpen(l.id));
                      }}
                      className="flex w-full justify-between gap-2 rounded px-2 py-1 text-left hover:bg-background aria-current:font-medium"
                    >
                      <span className="truncate">{l.name}</span>
                      {l.default && <span className="text-muted-foreground">default</span>}
                    </button>
                  </li>
                ))}
              </ul>
              <div className="flex flex-wrap gap-1 border-t pt-2">
                <button
                  type="button"
                  className={button}
                  onClick={() => void run(() => store.flush())}
                >
                  Save
                </button>
                <button type="button" className={button} onClick={() => setMode('save as')}>
                  Save as…
                </button>
                <button type="button" className={button} onClick={() => setMode('rename')}>
                  Rename…
                </button>
                <button
                  type="button"
                  className={button}
                  disabled={layout.default}
                  onClick={() => void run(() => store.change({ default: true }))}
                >
                  Make default
                </button>
                <button
                  type="button"
                  className={button}
                  disabled={layouts !== undefined && layouts.length < 2}
                  onClick={() => setMode('delete')}
                >
                  Delete…
                </button>
              </div>
            </>
          )}
          {(mode === 'save as' || mode === 'rename') && (
            <form
              className="flex flex-col gap-2"
              onSubmit={named(async (name) => {
                if (mode === 'rename') return store.change({ name });
                await Promise.all([store.flush(), flushDrawings()]);
                const id = crypto.randomUUID();
                await createLayout({ id, name, doc, copyDrawingsFrom: layout.id });
                onOpen(id);
              })}
            >
              <label className="flex flex-col gap-1">
                {mode === 'rename' ? 'New name' : 'Name of the copy'}
                <input
                  name="name"
                  required
                  maxLength={80}
                  defaultValue={mode === 'rename' ? layout.name : ''}
                  autoFocus
                  aria-invalid={error !== ''}
                  className="rounded border px-2 py-1"
                />
              </label>
              <Actions
                submit={mode === 'rename' ? 'Rename' : 'Save as'}
                error={error}
                onCancel={close}
              />
            </form>
          )}
          {mode === 'delete' && (
            <form
              className="flex flex-col gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                void run(async () => {
                  await flushDrawings();
                  await deleteLayout(layout.id);
                  forgetLayout(layout.id);
                  const next = (layouts ?? []).filter((l) => l.id !== layout.id);
                  // The server makes the most recently changed one the default.
                  const to = layout.default
                    ? next.toSorted((a, b) => b.updatedAt.localeCompare(a.updatedAt))[0]
                    : next.find((l) => l.default);
                  if (to) onOpen(to.id);
                });
              }}
            >
              <p>
                Delete “{layout.name}”
                {drawings > 0 && ` and its ${drawings} drawing${drawings === 1 ? '' : 's'}`}?
              </p>
              <Actions submit="Delete" error={error} onCancel={close} />
            </form>
          )}
        </dialog>
      )}
    </div>
  );
}

function Actions({
  submit,
  error,
  onCancel,
}: {
  submit: string;
  error: string;
  onCancel: () => void;
}) {
  return (
    <>
      {error && (
        <p role="alert" className="text-warning text-sm">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-1">
        <button type="button" onClick={onCancel} className={button}>
          Cancel
        </button>
        <button type="submit" className="rounded border px-2 py-1">
          {submit}
        </button>
      </div>
    </>
  );
}
