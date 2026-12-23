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

export interface DrawingAPI {
  list(): Promise<Stored[]>;
  /** Resolves to the drawings after the batch, or rejects with a Conflict. */
  batch(upserts: Stored[], deletes: { id: string; version: number }[]): Promise<Stored[]>;
}

export type SaveState = 'saved' | 'conflict' | 'failed';

const schema = 1;
const saveAfterMs = 500;
const retryAfterMs = 5_000;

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
  private readonly versions = new Map<string, number>();
  private pending = new Map<string, Change>();
  private timer: ReturnType<typeof setTimeout> | undefined;
  private saving: Promise<void> | undefined;
  private loaded: Promise<void> | undefined;
  private readonly listeners = new Set<(drawings: Drawing[], state?: SaveState) => void>();

  constructor(private readonly api: DrawingAPI) {}

  /** Calls f when the drawings change other than by the user, and with how a save went. */
  subscribe(f: (drawings: Drawing[], state?: SaveState) => void): () => void {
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

  apply(c: Change): void {
    if (c.kind === 'put') {
      const i = this.drawings.findIndex((d) => d.id === c.drawing.id);
      if (i < 0) this.drawings.push(c.drawing);
      else this.drawings[i] = c.drawing;
    } else {
      this.drawings = this.drawings.filter((d) => d.id !== c.id);
    }
    this.pending.set(c.kind === 'put' ? c.drawing.id : c.id, c);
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
    this.saving = this.send(batch);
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
      this.emit('saved');
    } catch (err) {
      // Edits made since go on top of the refused ones.
      for (const [id, c] of batch) if (!this.pending.has(id)) this.pending.set(id, c);
      if (err instanceof Conflict) {
        this.stored(err.items);
        // What is stored, with the user's edits on top.
        const mine = new Set(this.pending.keys());
        this.drawings = [
          ...err.items.filter((d) => !mine.has(d.id)).map(toDrawing),
          ...[...this.pending.values()].flatMap((c) => (c.kind === 'put' ? [c.drawing] : [])),
        ].sort((a, b) => a.z - b.z);
        this.emit('conflict');
        this.timer = setTimeout(() => void this.flush(), 0);
      } else {
        this.emit('failed');
        this.timer = setTimeout(() => void this.flush(), retryAfterMs);
      }
    } finally {
      this.saving = undefined;
    }
  }

  private stored(items: Stored[]): void {
    this.versions.clear();
    for (const d of items) this.versions.set(d.id, d.version);
  }

  private emit(state?: SaveState): void {
    for (const f of this.listeners) f(this.drawings, state);
  }
}
