// SPDX-License-Identifier: AGPL-3.0-only

import type { Drawing, Tool, View } from '../../chart/drawings/drawing';
import { type Change, DrawingLayer, type Steps } from '../../chart/drawings/layer';
import { drawLayer } from '../../chart/drawings/render';
import { snap } from '../../chart/drawings/snap';
import type { CandleChart } from '../../chart/engine/candle-chart';
import { barsBetween } from '../../chart/model/bars';

/** What the toolbar shows. */
export interface DrawingState {
  placing: Tool | null;
  selected: Drawing | undefined;
  hidden: number;
}

/**
 * Lets the user draw on a chart: pointer events on el in the capture phase, so a drawing
 * that takes the pointer can stop the chart panning (10-frontend §4), and keys while el
 * has focus.
 */
export function attachDrawings(
  el: HTMLElement,
  chart: CandleChart,
  opts: {
    onChange: (c: Change) => void;
    onState: (s: DrawingState) => void;
    steps: () => Steps;
    formatPrice: (p: number) => string;
  },
): { layer: DrawingLayer; destroy: () => void } {
  const measurer = document.createElement('canvas').getContext('2d');
  const view: View = {
    timeToX: chart.timeToX,
    xToTime: chart.xToTime,
    priceToY: chart.priceToY,
    yToPrice: chart.yToPrice,
    width: () => chart.paneSize().width,
    height: () => chart.paneSize().height,
    measure: (text) => {
      if (!measurer) return text.length * 7;
      measurer.font = `12px ${chart.palette().font}`;
      return measurer.measureText(text).width;
    },
    formatPrice: opts.formatPrice,
    barsBetween: (from, to) => barsBetween(chart.bars(), from, to, opts.steps().barMs),
    snap: (at, y) => snap(at, y, chart.bars(), opts.steps().barMs, chart.priceToY),
  };
  let shown = '';
  const redraw = () => {
    chart.redraw();
    const s: DrawingState = {
      placing: layer.placing?.tool ?? null,
      selected: layer.selection(),
      hidden: layer.drawings.filter((d) => d.hidden).length,
    };
    // Not on every pointer move of a drag: only what the toolbar shows.
    const { anchors: _, ...rest } = s.selected ?? { anchors: [] };
    const key = JSON.stringify([s.placing, rest, s.hidden]);
    if (key !== shown) {
      shown = key;
      opts.onState(s);
    }
  };
  const layer = new DrawingLayer(view, opts.onChange, redraw);
  const removeOverlay = chart.addOverlay({
    draw: (ctx) => drawLayer(ctx, view, layer, chart.palette()),
    cursorAt: (x, y) => {
      if (layer.placing) return 'crosshair';
      const hit = layer.hover(x, y);
      if (!hit) return null;
      if (layer.drawings.find((d) => d.id === hit.id)?.locked) return 'pointer';
      return hit.part === 'body' ? 'move' : 'grab';
    },
  });

  const local = (e: PointerEvent) => {
    const r = el.getBoundingClientRect();
    const x = e.clientX - r.left;
    const y = e.clientY - r.top;
    const { width, height } = chart.paneSize();
    // Not on the axes.
    return x <= width && y <= height ? { x, y } : null;
  };
  const down = (e: PointerEvent) => {
    const at = local(e);
    if (!at || e.button !== 0) return;
    el.focus({ preventScroll: true });
    if (!layer.pointerDown(at.x, at.y, e.pointerType === 'touch', e.altKey)) return;
    // Stops the compatibility mouse events the chart pans on; touch needs pan turned off.
    e.preventDefault();
    chart.setPanZoom(false);
    el.setPointerCapture?.(e.pointerId);
  };
  const move = (e: PointerEvent) => {
    const r = el.getBoundingClientRect();
    if (layer.pointerMove(e.clientX - r.left, e.clientY - r.top, e.altKey)) e.preventDefault();
  };
  const up = () => {
    layer.pointerUp();
    chart.setPanZoom(true);
  };
  const key = (e: KeyboardEvent) => {
    if (layer.keyDown(e.key, e.shiftKey, opts.steps(), e.ctrlKey || e.metaKey)) e.preventDefault();
  };
  el.addEventListener('pointerdown', down, true);
  el.addEventListener('pointermove', move, true);
  el.addEventListener('pointerup', up, true);
  el.addEventListener('pointercancel', up, true);
  el.addEventListener('keydown', key);
  return {
    layer,
    destroy: () => {
      el.removeEventListener('pointerdown', down, true);
      el.removeEventListener('pointermove', move, true);
      el.removeEventListener('pointerup', up, true);
      el.removeEventListener('pointercancel', up, true);
      el.removeEventListener('keydown', key);
      removeOverlay();
    },
  };
}
