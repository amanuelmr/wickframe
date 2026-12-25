// SPDX-License-Identifier: AGPL-3.0-only

import {
  type Colour,
  type Drawing,
  handles,
  labelHeight,
  labelPad,
  placed,
  type Shape,
  shapes,
  type View,
} from './drawing';
import type { DrawingLayer } from './layer';

/** The colours drawings are drawn in, from the design tokens. */
export interface Palette {
  ink: string;
  series: readonly string[];
  warning: string;
  background: string;
  font: string;
  up: string;
  down: string;
}

export const handleRadius = 5;

export function colourOf(palette: Palette, c: Colour): string {
  return c === 'ink' ? palette.ink : (palette.series[Number(c.slice(7)) - 1] ?? palette.ink);
}

/** Draws the layer's drawings, the one being placed, and the selection's handles. */
export function drawLayer(
  ctx: CanvasRenderingContext2D,
  view: View,
  layer: DrawingLayer,
  palette: Palette,
): void {
  ctx.save();
  ctx.font = `12px ${palette.font}`;
  ctx.textBaseline = 'middle';
  for (const d of layer.drawings) {
    if (d.hidden) continue;
    drawOne(ctx, view, d, palette, d.id === layer.selected);
    if (layer.unsaved.has(d.id)) drawUnsaved(ctx, view, d, palette);
  }
  const p = layer.placing;
  if (p && p.anchors.length > 0) {
    const anchors = placed(p.tool, [
      ...p.anchors,
      p.next ?? (p.anchors.at(-1) as Drawing['anchors'][number]),
    ]);
    drawOne(
      ctx,
      view,
      { id: '', tool: p.tool, anchors, style: layer.style, z: 0, locked: false, hidden: false },
      palette,
      true,
    );
  }
  ctx.restore();
}

function drawOne(
  ctx: CanvasRenderingContext2D,
  view: View,
  d: Drawing,
  palette: Palette,
  selected: boolean,
): void {
  const colour = colourOf(palette, d.style.color);
  ctx.strokeStyle = colour;
  ctx.fillStyle = colour;
  ctx.lineWidth = d.style.width;
  ctx.setLineDash(d.style.dash ? [6, 4] : []);
  for (const s of shapes(view, d)) {
    const c = s.kind !== 'line' && s.tone ? palette[s.tone] : colour;
    ctx.strokeStyle = c;
    ctx.fillStyle = c;
    drawShape(ctx, s);
  }
  if (!selected) return;
  ctx.setLineDash([]);
  ctx.lineWidth = 1.5;
  ctx.fillStyle = d.locked ? colour : palette.background;
  for (const h of handles(view, d)) {
    if (!h) continue;
    ctx.beginPath();
    ctx.arc(h.x, h.y, handleRadius, 0, 2 * Math.PI);
    ctx.fill();
    ctx.stroke();
  }
}

/** Marks a drawing the server refused with a warning sign at its first anchor. */
function drawUnsaved(
  ctx: CanvasRenderingContext2D,
  view: View,
  d: Drawing,
  palette: Palette,
): void {
  const at = handles(view, d).find((h) => h);
  if (!at) return;
  ctx.setLineDash([]);
  ctx.fillStyle = palette.warning;
  ctx.beginPath();
  ctx.arc(at.x, at.y - 14, 7, 0, 2 * Math.PI);
  ctx.fill();
  ctx.fillStyle = palette.background;
  ctx.textAlign = 'center';
  ctx.fillText('!', at.x, at.y - 14);
  ctx.textAlign = 'start';
}

function drawShape(ctx: CanvasRenderingContext2D, s: Shape): void {
  switch (s.kind) {
    case 'line':
      ctx.beginPath();
      ctx.moveTo(s.a.x, s.a.y);
      ctx.lineTo(s.b.x, s.b.y);
      ctx.stroke();
      return;
    case 'rect':
      ctx.strokeRect(s.a.x, s.a.y, s.b.x - s.a.x, s.b.y - s.a.y);
      ctx.globalAlpha = 0.1;
      ctx.fillRect(s.a.x, s.a.y, s.b.x - s.a.x, s.b.y - s.a.y);
      ctx.globalAlpha = 1;
      return;
    case 'label':
      // fillText draws the text as it is: a label is never markup.
      ctx.fillText(s.text, s.at.x + labelPad, s.at.y + labelHeight / 2);
  }
}
