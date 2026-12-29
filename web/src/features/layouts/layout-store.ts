// SPDX-License-Identifier: AGPL-3.0-only

import type { Layout, LayoutDoc, PatchLayoutInputBody } from '../../api/generated/wickframe';

/** A change refused because the layout changed elsewhere, with the layout as stored. */
export class Stale extends Error {
  constructor(readonly layout: Layout) {
    super('the layout changed elsewhere');
  }
}

/** A change the server refused and would refuse again, such as an invalid doc or a name used. */
export class Refused extends Error {}

export interface LayoutAPI {
  /** Resolves to the layout after the change, or rejects with a Stale or Refused. */
  update(id: string, version: number, patch: PatchLayoutInputBody): Promise<Layout>;
}

/** Saved, or saving: a change pending or in flight, or not saved: failed and retrying, or refused. */
export type SaveStatus = 'saved' | 'saving' | 'failed' | 'refused';

export interface LayoutSnapshot {
  layout: Layout;
  doc: LayoutDoc;
  status: SaveStatus;
  /** Why the last save was refused, or that the user's changes went on top of another's. */
  notice?: string;
}

const saveAfterMs = 500;
const retryAfterMs = 5_000;
const maxRetryAfterMs = 60_000;

// The server may send a doc's keys in another order than they were sent.
const canonical = (v: unknown) =>
  JSON.stringify(v, (_, x: unknown) =>
    x && typeof x === 'object' && !Array.isArray(x)
      ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => (a < b ? -1 : 1)))
      : x,
  );
const same = (a: unknown, b: unknown) => canonical(a) === canonical(b);

/**
 * The user's changes, those that differ from base, applied to the doc as stored, pane by
 * pane; a change of grid takes the user's panes whole. Which fields changed is returned too.
 */
function rebase(mine: LayoutDoc, base: LayoutDoc, stored: LayoutDoc) {
  const merge = (m: object, b: object, s: object) => {
    const out: Record<string, unknown> = { ...s };
    const changed = [...new Set([...Object.keys(m), ...Object.keys(b)])].filter(
      (k) => !same(m[k as keyof typeof m], b[k as keyof typeof b]),
    );
    for (const k of changed) {
      const v = m[k as keyof typeof m];
      if (v === undefined) delete out[k];
      else out[k] = v;
    }
    return { out, changed };
  };
  const { panes: mp, ...mTop } = mine;
  const { panes: bp, ...bTop } = base;
  const { panes: sp, ...sTop } = stored;
  const top = merge(mTop, bTop, sTop);
  if (mp.length !== bp.length || bp.length !== sp.length)
    return { doc: { ...top.out, panes: mp } as LayoutDoc, changed: [...top.changed, 'panes'] };
  const panes = mp.map((m, i) => merge(m, bp[i] as object, sp[i] as object));
  return {
    doc: { ...top.out, panes: panes.map((p) => p.out) } as unknown as LayoutDoc,
    changed: [...top.changed, ...panes.flatMap((p) => p.changed)],
  };
}

/**
 * A layout as the user sees it, saved in debounced PATCHes against the stored version
 * (09 §5). A change refused because the layout changed elsewhere is applied again on top
 * of the layout as stored, so no edit is dropped silently (NFR-REL-01); a change to the
 * visible range alone goes on top without a notice, as the last pan wins.
 */
export class LayoutStore {
  private layout: Layout;
  private doc: LayoutDoc;
  private status: SaveStatus = 'saved';
  private notice: string | undefined;
  private snap: LayoutSnapshot;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private saving: Promise<void> | undefined;
  private failures = 0;
  private readonly listeners = new Set<() => void>();
  private readonly moved = new Set<(doc: LayoutDoc) => void>();

  constructor(
    layout: Layout,
    private readonly api: LayoutAPI,
  ) {
    this.layout = layout;
    this.doc = layout.doc;
    this.snap = this.snapshot();
  }

  /** Calls f on every change; for useSyncExternalStore. */
  subscribe = (f: () => void): (() => void) => {
    this.listeners.add(f);
    return () => this.listeners.delete(f);
  };

  get = (): LayoutSnapshot => this.snap;

  /** Calls f when the doc changes other than by edit, so the view follows it. */
  onMoved(f: (doc: LayoutDoc) => void): () => void {
    this.moved.add(f);
    return () => this.moved.delete(f);
  }

  /** Whether there are changes the server has not acknowledged. A read-only layout's are never saved. */
  get unsaved(): boolean {
    return this.layout.access !== 'read' && !same(this.doc, this.layout.doc);
  }

  /** Takes a newer version, or another access, that another tab or user stored. */
  take(stored: Layout): void {
    if (this.saving) return;
    if (stored.version > this.layout.version) this.restore(stored);
    else if (stored.access !== this.layout.access)
      this.layout = { ...this.layout, access: stored.access };
    else return;
    this.emit();
  }

  /** Says the layout was deleted or is no longer shared with the user. */
  lost(): void {
    this.notice = 'This layout was deleted or is no longer shared with you';
    this.emit();
  }

  edit(doc: LayoutDoc): void {
    if (same(doc, this.doc)) return;
    this.doc = doc;
    this.notice = undefined;
    if (this.status !== 'failed') this.status = this.unsaved ? 'saving' : 'saved';
    this.emit();
    clearTimeout(this.timer);
    this.timer = setTimeout(() => void this.flush(), saveAfterMs);
  }

  /** Saves the doc now, after any save in flight. */
  async flush(): Promise<void> {
    clearTimeout(this.timer);
    await this.saving;
    if (!this.unsaved) return;
    this.saving = this.save().finally(() => {
      this.saving = undefined;
    });
    return this.saving;
  }

  /** Renames the layout or makes it the default, after saving the doc; rejects with a Refused. */
  async change(patch: Pick<PatchLayoutInputBody, 'name' | 'default'>): Promise<void> {
    await this.flush();
    try {
      this.layout = await this.api.update(this.layout.id, this.layout.version, patch);
    } catch (err) {
      if (!(err instanceof Stale)) throw err;
      this.restore(err.layout);
      this.layout = await this.api.update(this.layout.id, this.layout.version, patch);
    }
    this.emit();
  }

  private async save(): Promise<void> {
    try {
      this.layout = await this.api.update(this.layout.id, this.layout.version, { doc: this.doc });
      this.failures = 0;
      this.status = this.unsaved ? 'saving' : 'saved';
      if (this.unsaved) this.timer = setTimeout(() => void this.flush(), 0);
    } catch (err) {
      if (err instanceof Stale) {
        this.restore(err.layout);
        if (this.unsaved) return this.save();
        this.status = 'saved';
      } else if (err instanceof Refused) {
        // Sent again only once the user changes it, as it would be refused again.
        this.status = 'refused';
        this.notice = `Layout not saved: ${err.message}`;
      } else {
        this.status = 'failed';
        const wait = Math.min(retryAfterMs * 2 ** this.failures++, maxRetryAfterMs);
        this.timer = setTimeout(() => void this.flush(), wait);
      }
    }
    this.emit();
  }

  /** Takes the layout as stored, with the user's unsaved changes on top. */
  private restore(stored: Layout): void {
    const { doc, changed } = rebase(this.doc, this.layout.doc, stored.doc);
    this.layout = stored;
    const moved = !same(doc, this.doc);
    this.doc = doc;
    if (changed.some((k) => k !== 'range'))
      this.notice = 'The layout was changed elsewhere; your changes were applied on top';
    if (moved) for (const f of this.moved) f(doc);
  }

  private snapshot(): LayoutSnapshot {
    return {
      layout: this.layout,
      doc: this.doc,
      status: this.status,
      ...(this.notice !== undefined && { notice: this.notice }),
    };
  }

  private emit(): void {
    this.snap = this.snapshot();
    for (const f of this.listeners) f();
  }
}
