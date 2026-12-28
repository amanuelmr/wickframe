// SPDX-License-Identifier: AGPL-3.0-only

import {
  type Anchor,
  anchorCount,
  type Drawing,
  fibExtensionLevels,
  fibLevels,
  type Hit,
  hitTest,
  placed,
  type Style,
  type Tool,
  type View,
} from './drawing';

/** How many anchors a tool is placed with, where fewer than it keeps. */
const placedWith: Partial<Record<Tool, number>> = { position: 2 };

/** A drawing made, changed or deleted, to be saved. */
export type Change = { kind: 'put'; drawing: Drawing } | { kind: 'delete'; id: string };

interface Drag {
  hit: Hit;
  start: Anchor;
  orig: Drawing;
  moved: boolean;
}

/** A drawing before and after one change the user made; null where it did not exist. */
interface Step {
  before: Drawing | null;
  after: Drawing | null;
}

/** How many changes undo reaches back. */
const historyLength = 100;

/** Steps for the arrow keys: one bar and one tick, ten of each with Shift. */
export interface Steps {
  barMs: number;
  tick: number;
}

/**
 * The drawings on a chart and how the user works them (10-frontend §4): idle, placing a
 * tool's anchors, selected, and dragging a body or a handle. Pointer positions are CSS
 * pixels of the price pane; a pointer handler returns true when it took the pointer, so
 * the chart must not also pan.
 */
export class DrawingLayer {
  /** Drawings the server refused to save, marked until they are edited or deleted. */
  unsaved: ReadonlySet<string> = new Set();
  drawings: Drawing[] = [];
  selected: string | null = null;
  /** The anchors placed so far and where the next would go. */
  placing: { tool: Tool; anchors: Anchor[]; next: Anchor | null } | null = null;
  style: Style = { color: 'ink', width: 2, dash: false };
  private drag: Drag | null = null;
  private undos: Step[] = [];
  private redos: Step[] = [];

  constructor(
    private readonly view: View,
    private readonly onChange: (c: Change) => void,
    private readonly redraw: () => void,
    private readonly newId: () => string = () => crypto.randomUUID(),
  ) {}

  get dragging(): boolean {
    return this.drag !== null;
  }

  selection(): Drawing | undefined {
    return this.drawings.find((d) => d.id === this.selected);
  }

  /** Replaces the drawings, keeping the selection if it is still there. */
  load(drawings: Drawing[]): void {
    this.drawings = [...drawings].sort((a, b) => a.z - b.z);
    if (!this.selection()) this.selected = null;
    this.redraw();
  }

  startPlacing(tool: Tool): void {
    this.placing = { tool, anchors: [], next: null };
    this.selected = null;
    this.redraw();
  }

  hover(x: number, y: number, touch = false): Hit | null {
    return hitTest(this.view, this.drawings, { x, y }, touch);
  }

  /** free holds snapping off, as the modifier key does. */
  pointerDown(x: number, y: number, touch = false, free = false): boolean {
    const at = this.at(x, y, free);
    if (this.placing) {
      if (!at) return true;
      const { tool, anchors } = this.placing;
      anchors.push(at);
      if (anchors.length === (placedWith[tool] ?? anchorCount[tool]))
        this.create(tool, placed(tool, anchors));
      this.redraw();
      return true;
    }
    const hit = this.hover(x, y, touch);
    const was = this.selected;
    this.selected = hit?.id ?? null;
    const d = this.selection();
    if (hit && d && !d.locked && at) this.drag = { hit, start: at, orig: d, moved: false };
    if (hit || was) this.redraw();
    return hit !== null;
  }

  pointerMove(x: number, y: number, free = false): boolean {
    if (this.placing) {
      if (this.placing.anchors.length === 0) return false;
      this.placing.next = this.at(x, y, free);
      this.redraw();
      return true;
    }
    const drag = this.drag;
    if (!drag) return false;
    const at = this.at(x, y, free);
    if (!at) return true;
    const { orig, hit } = drag;
    let anchors: Anchor[];
    if (hit.part === 'body') {
      // By the same time and price, so a drawing keeps its span across gaps and weekends,
      // which bars spaced by index would stretch or squeeze.
      const dt = at.t - drag.start.t;
      const dp = at.p - drag.start.p;
      anchors = orig.anchors.map((a) => ({ t: a.t + dt, p: a.p + dp }));
    } else {
      anchors = orig.anchors.map((a, i) => (i === hit.part ? at : a));
    }
    drag.moved = true;
    this.replace({ ...orig, anchors });
    this.redraw();
    return true;
  }

  pointerUp(): void {
    const drag = this.drag;
    this.drag = null;
    const d = this.selection();
    if (drag?.moved && d) {
      this.record(drag.orig, d);
      this.onChange({ kind: 'put', drawing: d });
    }
  }

  /** Reverts the last change the user made, saving it as any other change. */
  undo(): boolean {
    return this.travel(this.undos, this.redos, 'before');
  }

  redo(): boolean {
    return this.travel(this.redos, this.undos, 'after');
  }

  /** Returns true when the key was handled. mod is Ctrl, or Cmd on macOS. */
  keyDown(key: string, shift: boolean, steps: Steps, mod = false): boolean {
    if (mod && key.toLowerCase() === 'z' && !this.drag) return shift ? this.redo() : this.undo();
    if (key === 'Escape') {
      if (!this.placing && !this.selected) return false;
      this.placing = null;
      this.selected = null;
      this.redraw();
      return true;
    }
    const d = this.selection();
    if (!d || d.locked) return false;
    if ((key === 'Delete' || key === 'Backspace') && !d.alert) {
      this.remove(d.id);
      return true;
    }
    const n = shift ? 10 : 1;
    const [dt, dp] =
      key === 'ArrowLeft'
        ? [-n * steps.barMs, 0]
        : key === 'ArrowRight'
          ? [n * steps.barMs, 0]
          : key === 'ArrowUp'
            ? [0, n * steps.tick]
            : key === 'ArrowDown'
              ? [0, -n * steps.tick]
              : [0, 0];
    if (dt === 0 && dp === 0) return false;
    this.edit(d.id, { anchors: d.anchors.map((a) => ({ t: a.t + dt, p: a.p + dp })) });
    return true;
  }

  /** Changes a drawing's style, text, lock or visibility, or its anchors. */
  edit(
    id: string,
    patch: Partial<Pick<Drawing, 'anchors' | 'style' | 'text' | 'locked' | 'hidden'>>,
  ): void {
    const d = this.drawings.find((x) => x.id === id);
    if (!d) return;
    const next = { ...d, ...patch };
    this.record(d, next);
    this.replace(next);
    if (next.hidden && this.selected === id) this.selected = null;
    this.onChange({ kind: 'put', drawing: next });
    this.redraw();
  }

  remove(id: string): void {
    const d = this.drawings.find((x) => x.id === id);
    if (d) this.record(d, null);
    this.drawings = this.drawings.filter((d) => d.id !== id);
    if (this.selected === id) this.selected = null;
    this.onChange({ kind: 'delete', id });
    this.redraw();
  }

  showAll(): void {
    for (const d of this.drawings) if (d.hidden) this.edit(d.id, { hidden: false });
  }

  private create(tool: Tool, anchors: Anchor[]): void {
    const levels =
      tool === 'fib_retracement'
        ? fibLevels
        : tool === 'fib_extension'
          ? fibExtensionLevels
          : undefined;
    const style: Style = levels ? { ...this.style, levels: [...levels] } : { ...this.style };
    const d: Drawing = {
      id: this.newId(),
      tool,
      anchors,
      style,
      ...(tool === 'text' && { text: 'Text' }),
      z: Math.max(0, ...this.drawings.map((x) => x.z + 1)),
      locked: false,
      hidden: false,
    };
    this.record(null, d);
    this.drawings.push(d);
    this.selected = d.id;
    this.placing = null;
    this.onChange({ kind: 'put', drawing: d });
  }

  private record(before: Drawing | null, after: Drawing | null): void {
    this.undos.push({ before, after });
    if (this.undos.length > historyLength) this.undos.shift();
    this.redos = [];
  }

  /** Takes the last step from one history to the other and puts back its side. */
  private travel(from: Step[], to: Step[], side: 'before' | 'after'): boolean {
    const step = from.pop();
    if (!step) return false;
    to.push(step);
    const d = step[side];
    const id = (step.before ?? step.after)?.id as string;
    if (d) {
      if (this.drawings.some((x) => x.id === id)) this.replace(d);
      else this.drawings = [...this.drawings, d].sort((a, b) => a.z - b.z);
      this.onChange({ kind: 'put', drawing: d });
    } else {
      this.drawings = this.drawings.filter((x) => x.id !== id);
      if (this.selected === id) this.selected = null;
      this.onChange({ kind: 'delete', id });
    }
    this.redraw();
    return true;
  }

  private replace(d: Drawing): void {
    this.drawings = this.drawings.map((x) => (x.id === d.id ? d : x));
  }

  private at(x: number, y: number, free: boolean): Anchor | null {
    const t = this.view.xToTime(x);
    const p = this.view.yToPrice(y);
    if (t === null || p === null) return null;
    // Times are whole ms, as stored.
    const at = { t: Math.round(t), p };
    return free || !this.view.snap ? at : this.view.snap(at, y);
  }
}
