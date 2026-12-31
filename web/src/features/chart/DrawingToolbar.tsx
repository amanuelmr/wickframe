// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react';
import { type Colour, type Drawing, maxText, type Tool } from '../../chart/drawings/drawing';
import type { DrawingLayer } from '../../chart/drawings/layer';
import { drawingAlerts } from '../alerts/AlertForm';
import type { DrawingState } from './drawings';

const tools: [Tool, string][] = [
  ['trend_line', 'Trend line'],
  ['ray', 'Ray'],
  ['horizontal_line', 'Horizontal line'],
  ['vertical_line', 'Vertical line'],
  ['rectangle', 'Rectangle'],
  ['fib_retracement', 'Fib retracement'],
  ['text', 'Text'],
  ['parallel_channel', 'Parallel channel'],
  ['fib_extension', 'Fib extension'],
  ['position', 'Long/short position'],
  ['price_range', 'Price range'],
  ['date_range', 'Date range'],
];

const colours: [Colour, string][] = [
  ['ink', 'Ink'],
  ...[1, 2, 3, 4, 5, 6].map((i): [Colour, string] => [`series-${i}` as Colour, `Colour ${i}`]),
];

const swatch = (c: Colour) => (c === 'ink' ? 'var(--chart-line)' : `var(--chart-${c})`);

const button =
  'rounded-md border border-border px-2 py-1 text-xs focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2 aria-pressed:bg-accent aria-pressed:text-accent-foreground';

/** Picks a tool, and restyles, locks, hides or deletes the selected drawing. */
export function DrawingToolbar({
  layer,
  state,
  onAlert,
}: {
  layer: DrawingLayer | undefined;
  state: DrawingState;
  /** Makes an alert on the selected drawing, for the drawings that take one. */
  onAlert?: ((d: Drawing) => void) | undefined;
}) {
  // An alert line is dragged, but styled and deleted with its alert.
  const d = state.selected?.alert ? undefined : state.selected;
  const edit = (patch: Partial<Drawing>) => d && layer?.edit(d.id, patch);
  return (
    <div role="toolbar" aria-label="Drawing tools" className="flex flex-wrap items-center gap-1">
      {tools.map(([tool, label]) => (
        <button
          key={tool}
          type="button"
          aria-pressed={state.placing === tool}
          onClick={() => layer?.startPlacing(tool)}
          className={button}
        >
          {label}
        </button>
      ))}
      {state.hidden > 0 && (
        <button type="button" onClick={() => layer?.showAll()} className={button}>
          Show {state.hidden} hidden
        </button>
      )}
      {d && (
        <fieldset className="ml-2 flex flex-wrap items-center gap-1 border-border border-l pl-2">
          <legend className="sr-only">Selected drawing</legend>
          {colours.map(([c, label]) => (
            <button
              key={c}
              type="button"
              aria-label={label}
              aria-pressed={d.style.color === c}
              disabled={d.locked}
              onClick={() => edit({ style: { ...d.style, color: c } })}
              className="size-6 rounded-full border-2 border-surface outline-1 outline-border focus-visible:outline-2 focus-visible:outline-accent aria-pressed:outline-2 aria-pressed:outline-foreground disabled:opacity-50"
              style={{ background: swatch(c) }}
            />
          ))}
          <label className="flex items-center gap-1 text-xs">
            Width
            <select
              value={d.style.width}
              disabled={d.locked}
              onChange={(e) => edit({ style: { ...d.style, width: Number(e.target.value) } })}
              className="rounded border px-1 py-0.5"
            >
              {[1, 2, 3, 4].map((w) => (
                <option key={w} value={w}>
                  {w}
                </option>
              ))}
            </select>
          </label>
          <label className="flex items-center gap-1 text-xs">
            <input
              type="checkbox"
              checked={d.style.dash}
              disabled={d.locked}
              onChange={(e) => edit({ style: { ...d.style, dash: e.target.checked } })}
              className="m-1 size-4 accent-accent"
            />
            Dashed
          </label>
          {d.tool === 'text' && (
            <input
              aria-label="Text"
              value={d.text ?? ''}
              maxLength={maxText}
              disabled={d.locked}
              onChange={(e) => edit({ text: e.target.value })}
              className="rounded border px-1 py-0.5 text-xs"
            />
          )}
          <button
            type="button"
            aria-pressed={d.locked}
            onClick={() => edit({ locked: !d.locked })}
            className={button}
          >
            {d.locked ? 'Unlock' : 'Lock'}
          </button>
          <button type="button" onClick={() => edit({ hidden: true })} className={button}>
            Hide
          </button>
          {onAlert && drawingAlerts[d.tool] && (
            <button type="button" onClick={() => onAlert(d)} className={button}>
              Alert
            </button>
          )}
          <button
            type="button"
            disabled={d.locked}
            onClick={() => layer?.remove(d.id)}
            className={`${button} disabled:opacity-50`}
          >
            Delete
          </button>
        </fieldset>
      )}
      {state.selected && <Position key={state.selected.id} layer={layer} d={state.selected} />}
    </div>
  );
}

/** Moves the selected drawing, or alert line, by typed prices and times: dragging's alternative. */
function Position({ layer, d }: { layer: DrawingLayer | undefined; d: Drawing }) {
  const [open, setOpen] = useState(false);
  // Read when opened: the toolbar is not re-rendered as a drag moves the anchors.
  const anchors = layer?.selection()?.anchors ?? d.anchors;
  return (
    <details onToggle={(e) => setOpen(e.currentTarget.open)} className="relative text-xs">
      <summary className={`${button} cursor-pointer list-none`}>Position</summary>
      {open && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            const f = new FormData(e.currentTarget);
            layer?.edit(d.id, {
              anchors: anchors.map((a, i) => ({
                t: d.alert ? a.t : Date.parse(`${f.get(`t${i}`)}Z`),
                p: Number(f.get(`p${i}`)),
              })),
            });
          }}
          className="absolute z-20 mt-1 flex flex-col gap-1 rounded border bg-surface p-2 shadow"
        >
          {anchors.map((a, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: anchors have no identity but their place.
            <fieldset key={i} className="flex gap-1">
              <legend className="sr-only">Point {i + 1}</legend>
              <label className="flex flex-col">
                Price
                <input
                  name={`p${i}`}
                  type="number"
                  step="any"
                  required
                  defaultValue={a.p}
                  className="w-28 rounded border px-1 py-0.5"
                />
              </label>
              {!d.alert && (
                <label className="flex flex-col">
                  Time (UTC)
                  <input
                    name={`t${i}`}
                    type="datetime-local"
                    step="1"
                    required
                    defaultValue={new Date(a.t).toISOString().slice(0, 19)}
                    className="rounded border px-1 py-0.5"
                  />
                </label>
              )}
            </fieldset>
          ))}
          <button type="submit" disabled={d.locked} className={`${button} disabled:opacity-50`}>
            Move
          </button>
        </form>
      )}
    </details>
  );
}
