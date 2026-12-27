// SPDX-License-Identifier: AGPL-3.0-only

import type { Drawing as Stored } from '../../api/generated/wickframe';
import type { Drawing } from '../../chart/drawings/drawing';
import type { Change } from '../../chart/drawings/layer';

/** A batch the server refused because a drawing changed elsewhere, with the drawings as stored. */
export class Conflict extends Error {
  constructor(readonly items: Stored[]) {
    super('a drawing changed elsewhere');
  }
}

/** A batch the server refused as invalid: the field refused, and the change if it said which. */
export class Invalid extends Error {
  constructor(
    readonly field: string,
    readonly at?: { list: 'upserts' | 'deletes'; index: number },
  ) {
    super(`invalid ${field}`);
  }
}

export interface DrawingAPI {
  list(): Promise<Stored[]>;
  /** Resolves to the drawings after the batch, or rejects with a Conflict or Invalid. */
  batch(upserts: Stored[], deletes: { id: string; version: number }[]): Promise<Stored[]>;
}

export type SaveState = 'saved' | 'conflict' | 'invalid' | 'failed';

const schema = 1;
const saveAfterMs = 500;
const retryAfterMs = 5_000;
const maxRetryAfterMs = 60_000;

const toDrawing = ({ id, tool, anchors, style, text, z, locked, hidden }: Stored): Drawing => ({
  id,
  tool,
  anchors,
  style: style as Drawing['style'],
  ...(text !== undefined && { text }),
  z,
  locked,
  hidden,
});

/**
 * One instrument's drawings as the user sees them, saved in debounced batches with
 * optimistic updates and version checks (10-frontend §4). A refused batch is applied
 * again on top of what is stored, so no edit is dropped silently (NFR-REL-01).
 */
export class DrawingStore {
  drawings: Drawing[] = [];
  /** The drawings whose change the server refused as invalid, with the field refused. */
  readonly refused = new Map<string, string>();
  private readonly versions = new Map<string, number>();
  private pending = new Map<string, Change>();
  private timer: ReturnType<typeof setTimeout> | undefined;
  private saving: Promise<void> | undefined;
  private loaded: Promise<void> | undefined;
  private failures = 0;
  private readonly listeners = new Set<
    (drawings: Drawing[], state?: SaveState, field?: string) => void
  >();

  constructor(private readonly api: DrawingAPI) {}

  /**
   * Calls f when the drawings change other than by the user, and with how a save went:
   * 'invalid' while a change is refused, with the field refused.
   */
  subscribe(f: (drawings: Drawing[], state?: SaveState, field?: string) => void): () => void {
    this.listeners.add(f);
    return () => this.listeners.delete(f);
  }

  /** Reads the drawings once; later calls wait for the same read. */
  load(): Promise<void> {
    this.loaded ??= this.api.list().then(
      (items) => {
        this.drawings = items.map(toDrawing).sort((a, b) => a.z - b.z);
        this.stored(items);
        this.emit();
      },
      (err: unknown) => {
        this.loaded = undefined;
        throw err;
      },
    );
    return this.loaded;
  }

  /**
   * Reads the drawings again, as another tab changed them, keeping the changes made here
   * that are not saved yet and the versions they were made to.
   */
  async refresh(): Promise<void> {
    await this.saving;
    const items = await this.api.list();
    const mine = new Set([...this.pending.keys(), ...this.refused.keys()]);
    const kept = [...this.versions].filter(([id]) => mine.has(id));
    this.stored(items);
    for (const [id, v] of kept) this.versions.set(id, v);
    this.drawings = [
      ...items.filter((d) => !mine.has(d.id)).map(toDrawing),
      ...this.drawings.filter((d) => mine.has(d.id)),
    ].sort((a, b) => a.z - b.z);
    this.emit();
  }

  apply(c: Change): void {
    if (c.kind === 'put') {
      const i = this.drawings.findIndex((d) => d.id === c.drawing.id);
      if (i < 0) this.drawings.push(c.drawing);
      else this.drawings[i] = c.drawing;
    } else {
      this.drawings = this.drawings.filter((d) => d.id !== c.id);
    }
    const id = c.kind === 'put' ? c.drawing.id : c.id;
    this.refused.delete(id);
    this.pending.set(id, c);
    clearTimeout(this.timer);
    this.timer = setTimeout(() => void this.flush(), saveAfterMs);
  }

  /** Saves what is pending now, after any save in flight. */
  async flush(): Promise<void> {
    clearTimeout(this.timer);
    await this.saving;
    if (this.pending.size === 0) return;
    const batch = this.pending;
    this.pending = new Map();
    this.saving = this.send(batch).finally(() => {
      this.saving = undefined;
    });
    return this.saving;
  }

  private async send(batch: Map<string, Change>): Promise<void> {
    const upserts: Stored[] = [];
    const deletes: { id: string; version: number }[] = [];
    for (const c of batch.values()) {
      if (c.kind === 'put')
        upserts.push({ ...c.drawing, v: schema, version: this.versions.get(c.drawing.id) ?? 0 });
      else if (this.versions.has(c.id))
        deletes.push({ id: c.id, version: this.versions.get(c.id) as number });
    }
    try {
      if (upserts.length + deletes.length > 0) this.stored(await this.api.batch(upserts, deletes));
      this.failures = 0;
      this.emit('saved');
    } catch (err) {
      if (err instanceof Invalid) return this.refuse(batch, err, { upserts, deletes });
      // Edits made since go on top of the refused ones.
      for (const [id, c] of batch) if (!this.pending.has(id)) this.pending.set(id, c);
      if (err instanceof Conflict) {
        this.stored(err.items);
        // What is stored, with the user's edits on top.
        const mine = new Set([...this.pending.keys(), ...this.refused.keys()]);
        this.drawings = [
          ...err.items.filter((d) => !mine.has(d.id)).map(toDrawing),
          ...[...this.pending.values()].flatMap((c) => (c.kind === 'put' ? [c.drawing] : [])),
          ...this.drawings.filter((d) => this.refused.has(d.id) && !this.pending.has(d.id)),
        ].sort((a, b) => a.z - b.z);
        this.emit('conflict');
        this.timer = setTimeout(() => void this.flush(), 0);
      } else {
        this.emit('failed');
        const wait = Math.min(retryAfterMs * 2 ** this.failures++, maxRetryAfterMs);
        this.timer = setTimeout(() => void this.flush(), wait);
      }
    }
  }

  /**
   * Keeps a refused change back until the user edits or deletes its drawing, as it
   * would be refused again, and sends the rest of its batch again.
   */
  private async refuse(
    batch: Map<string, Change>,
    err: Invalid,
    sent: Record<'upserts' | 'deletes', { id: string }[]>,
  ): Promise<void> {
    const id = err.at ? sent[err.at.list][err.at.index]?.id : undefined;
    if (id === undefined && batch.size > 1) {
      // The server did not say which, so halve the batch until the change is alone.
      const changes = [...batch];
      const half = Math.ceil(changes.length / 2);
      await this.send(new Map(changes.slice(0, half)));
      await this.send(new Map(changes.slice(half)));
      return;
    }
    const refused = id ?? (batch.keys().next().value as string);
    batch.delete(refused);
    // An edit made since is sent instead.
    if (!this.pending.has(refused)) this.refused.set(refused, err.field);
    for (const [k, c] of batch) if (!this.pending.has(k)) this.pending.set(k, c);
    this.emit('invalid');
    if (batch.size > 0) {
      clearTimeout(this.timer);
      this.timer = setTimeout(() => void this.flush(), 0);
    }
  }

  private stored(items: Stored[]): void {
    this.versions.clear();
    for (const d of items) this.versions.set(d.id, d.version);
  }

  private emit(state?: SaveState): void {
    const [field] = this.refused.values();
    if (state === 'saved' && field !== undefined) state = 'invalid';
    if (state === 'invalid' && field === undefined) state = 'saved';
    for (const f of this.listeners) f(this.drawings, state, field);
  }
}
