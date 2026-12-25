// SPDX-License-Identifier: AGPL-3.0-only

import type { CandleChart } from '../../chart/engine/candle-chart';

/**
 * Draws a dashed line before the first bar of each trading day of a session market, in its
 * time zone, as zone() gives it; nothing while zone() is undefined. The time axis leaves the
 * closed hours out, so this shows where they were (FR-DATA-11).
 */
export function attachSessionBreaks(chart: CandleChart, zone: () => string | undefined) {
  const formats = new Map<string, Intl.DateTimeFormat>();
  const days = new Map<number, string>();
  const dayOf = (t: number, tz: string) => {
    let d = days.get(t);
    if (d === undefined) {
      let f = formats.get(tz);
      if (!f) {
        f = new Intl.DateTimeFormat('en-CA', { timeZone: tz, dateStyle: 'short' });
        formats.set(tz, f);
      }
      d = f.format(t);
      days.set(t, d);
    }
    return d;
  };
  return chart.addOverlay({
    draw: (ctx) => {
      const tz = zone();
      if (!tz) return;
      const bars = chart.bars();
      const { width, height } = chart.paneSize();
      ctx.save();
      ctx.strokeStyle = chart.palette().ink;
      ctx.globalAlpha = 0.35;
      ctx.setLineDash([3, 3]);
      ctx.beginPath();
      for (let i = 1; i < bars.length; i++) {
        const before = (bars[i - 1] as (typeof bars)[number]).t;
        const t = (bars[i] as (typeof bars)[number]).t;
        if (dayOf(before, tz) === dayOf(t, tz)) continue;
        const x0 = chart.timeToX(before);
        const x1 = chart.timeToX(t);
        if (x0 === null || x1 === null) continue;
        const x = Math.round((x0 + x1) / 2) + 0.5;
        if (x < 0 || x > width) continue;
        ctx.moveTo(x, 0);
        ctx.lineTo(x, height);
      }
      ctx.stroke();
      ctx.restore();
    },
  });
}
