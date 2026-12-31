// SPDX-License-Identifier: AGPL-3.0-only

import type { Readout } from '../../chart/engine/candle-chart';
import { formatChange, formatPercent, formatPrice, formatVolume } from '../../lib/format';

/**
 * An indicator as the readout names it; one with a fixed range shows two decimals, and its
 * volumes are shortened as the bar's volume is.
 */
export interface ReadoutIndicator {
  key: string;
  label: string;
  outputs: string[];
  volumes?: string[];
  range: boolean;
}

const none = '—';

/** An indicator's value as the legend and the data table show it. */
export function formatIndicator(
  ind: ReadoutIndicator,
  output: string,
  x: number | null | undefined,
  decimals: number,
): string {
  if (x == null) return none;
  return ind.volumes?.includes(output) ? formatVolume(x) : formatPrice(x, ind.range ? 2 : decimals);
}

const day = (t: number) =>
  new Date(t).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' });
const hours = (t: number) => new Date(t).toISOString().slice(11, 16);

/** A gap's stretch in UTC, such as 7 Nov 07:00–21:00 UTC, its end being the first bar after it. */
export function gapSpan(from: number, to: number): string {
  const end = day(to) === day(from) ? hours(to) : `${day(to)} ${hours(to)}`;
  return `${day(from)} ${hours(from)}–${end} UTC`;
}

/**
 * Builds the readout in el and returns the function that shows a readout in it. It writes
 * text into the elements it made rather than render, as it changes on every live update.
 * A value's width only grows, so the readout does not jump as the crosshair moves.
 */
export function readoutView(
  el: HTMLElement,
  indicators: ReadoutIndicator[],
): (readout: Readout | undefined, decimals: number, source?: string) => void {
  const row = () =>
    el.appendChild(Object.assign(document.createElement('div'), { className: 'flex gap-2' }));
  const span = (parent: HTMLElement, className: string, text = '') =>
    parent.appendChild(
      Object.assign(document.createElement('span'), { className, textContent: text }),
    );
  const value = (parent: HTMLElement, label: string) => {
    const pair = span(parent, 'flex gap-1');
    if (label) span(pair, 'text-muted-foreground', label);
    return span(pair, 'inline-block text-right');
  };
  el.replaceChildren();
  const bar = row();
  const o = value(bar, 'O');
  const h = value(bar, 'H');
  const l = value(bar, 'L');
  const c = value(bar, 'C');
  const change = value(bar, '');
  const v = value(bar, 'V');
  const lines = indicators.map((ind) => {
    const line = row();
    const label = span(line, '', ind.label);
    return { ind, line, label, values: ind.outputs.map(() => value(line, '')) };
  });
  const gap = span(row(), 'text-muted-foreground');
  const write = (target: HTMLElement, text: string) => {
    target.textContent = text;
    if (text.length > Number.parseFloat(target.style.minWidth || '0'))
      target.style.minWidth = `${text.length}ch`;
  };
  return (readout, decimals, source) => {
    const g = readout?.gap;
    gap.textContent = g ? `No data from ${source ?? 'the source'} · ${gapSpan(g.from, g.to)}` : '';
    const b = readout?.bar;
    write(o, b ? formatPrice(b.o, decimals) : none);
    write(h, b ? formatPrice(b.h, decimals) : none);
    write(l, b ? formatPrice(b.l, decimals) : none);
    write(c, b ? formatPrice(b.c, decimals) : none);
    write(v, b ? formatVolume(b.v) : none);
    const previous = readout?.previousClose;
    const diff = b && previous !== undefined ? b.c - previous : undefined;
    write(
      change,
      diff === undefined || previous === undefined
        ? none
        : `${formatChange(diff, decimals)} (${formatPercent(diff / previous)})`,
    );
    // Its direction as shown: a change that rounds to zero is flat.
    const shown = diff === undefined ? 0 : Math.round(diff * 10 ** decimals);
    change.className = `inline-block text-right ${shown > 0 ? 'text-up' : shown < 0 ? 'text-down' : 'text-muted-foreground'}`;
    for (const { ind, line, label, values } of lines) {
      const r = readout?.indicators.find((i) => i.key === ind.key);
      label.style.color = r?.color ?? '';
      // One in a pane of its own reads out at the top of that pane.
      if (r?.top !== undefined) {
        line.className = 'absolute flex gap-2 rounded-sm bg-surface/80 px-1';
        line.style.top = `${r.top}px`;
      }
      for (const [i, output] of ind.outputs.entries()) {
        const x = r?.values[output];
        const target = values[i] as HTMLElement;
        target.style.color = r?.color ?? '';
        write(target, formatIndicator(ind, output, x, decimals));
      }
    }
  };
}
