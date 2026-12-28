// SPDX-License-Identifier: AGPL-3.0-only

import type { CandleChart } from '../../chart/engine/candle-chart';

type Synced = Pick<CandleChart, 'setCrosshair' | 'view' | 'setView'>;

/**
 * The crosshair and visible range shared by a grid's charts (FR-CHART-09). Only the chart
 * the pointer is over leads, so a chart following another never echoes back to it.
 */
export class GridSync {
  crosshair = false;
  range = false;
  private readonly charts = new Map<number, Synced>();
  private leader: number | undefined;

  /** Adds the chart of pane i until the returned func is called. */
  join(i: number, chart: Synced): () => void {
    this.charts.set(i, chart);
    return () => {
      if (this.charts.get(i) === chart) this.charts.delete(i);
    };
  }

  /** Makes pane i the one the others follow, as the pointer is over it. */
  lead(i: number): void {
    this.leader = i;
  }

  /** Pane i's crosshair moved to the bar open at t. */
  crosshairAt(i: number, t: number | undefined): void {
    if (this.crosshair && i === this.leader) for (const c of this.others(i)) c.setCrosshair(t);
  }

  /** Pane i's view changed. */
  viewed(i: number): void {
    const v = this.charts.get(i)?.view();
    if (this.range && i === this.leader && v) for (const c of this.others(i)) c.setView(v);
  }

  private others(i: number) {
    return [...this.charts].filter(([j]) => j !== i).map(([, c]) => c);
  }
}
