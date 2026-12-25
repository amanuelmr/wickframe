// SPDX-License-Identifier: AGPL-3.0-only

/** The NOTICE of the chart library, which every image of a chart carries (ADR-0005). */
export const libraryNotice = 'TradingView Lightweight Charts™ Copyright (с) 2025 TradingView, Inc.';

/** A snapshot's file name, such as BTCUSDT-1h-2026-12-25.png, dated in UTC. */
export function snapshotName(instrument: string, tf: string, now: number): string {
  const symbol = instrument.slice(instrument.indexOf(':') + 1).replace(/[^\w.-]/g, '_');
  return `${symbol}-${tf}-${new Date(now).toISOString().slice(0, 10)}.png`;
}

/** The legend's rows as text, each of its values separated by a space, empty rows left out. */
export function legendLines(el: HTMLElement): string[] {
  const leaves = (n: Element): string[] =>
    n.children.length === 0 ? [n.textContent ?? ''] : [...n.children].flatMap(leaves);
  return [...el.children]
    .map((row) => leaves(row).filter(Boolean).join(' '))
    .filter((line) => line !== '');
}

export interface SnapshotText {
  header: string[];
  footer: string[];
}

export interface SnapshotColours {
  background: string;
  ink: string;
  muted: string;
  font: string;
}

const lineHeight = 18;
const pad = 8;

/**
 * The chart's image with the header's lines above it and the footer's below, in CSS pixels
 * times scale, the screenshot's own pixel ratio.
 */
export function composeSnapshot(
  shot: HTMLCanvasElement,
  text: SnapshotText,
  colours: SnapshotColours,
  scale: number,
): HTMLCanvasElement {
  const band = (lines: string[]) => (lines.length === 0 ? 0 : 2 * pad + lines.length * lineHeight);
  const top = band(text.header);
  const out = document.createElement('canvas');
  out.width = shot.width;
  out.height = shot.height + Math.round((top + band(text.footer)) * scale);
  const ctx = out.getContext('2d');
  if (!ctx) throw new Error('the browser cannot draw the image');
  ctx.fillStyle = colours.background;
  ctx.fillRect(0, 0, out.width, out.height);
  ctx.drawImage(shot, 0, Math.round(top * scale));
  ctx.scale(scale, scale);
  ctx.textBaseline = 'middle';
  const write = (lines: string[], y0: number) =>
    lines.forEach((line, i) => {
      ctx.font = `${i === 0 ? 600 : 400} 12px ${colours.font}`;
      ctx.fillStyle = i === 0 ? colours.ink : colours.muted;
      ctx.fillText(line, pad, y0 + pad + (i + 0.5) * lineHeight);
    });
  write(text.header, 0);
  write(text.footer, top + shot.height / scale);
  return out;
}

/** Saves a canvas as a PNG file through the browser's download. */
export async function downloadPNG(canvas: HTMLCanvasElement, name: string): Promise<void> {
  const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'));
  if (!blob) throw new Error('the browser could not encode the image');
  const url = URL.createObjectURL(blob);
  const a = Object.assign(document.createElement('a'), { href: url, download: name });
  a.click();
  URL.revokeObjectURL(url);
}
