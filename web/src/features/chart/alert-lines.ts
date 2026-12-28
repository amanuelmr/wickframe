// SPDX-License-Identifier: AGPL-3.0-only

import type { AlertBody, AlertSettings } from '../../api/generated/wickframe';
import type { Drawing } from '../../chart/drawings/drawing';

type Side = 'b' | 'upper';

/** The id of an alert's threshold line on the chart. */
const lineId = (alert: string, side: Side) => `alert:${alert}:${side}`;

/**
 * The value thresholds of the alerts on a chart's instrument and timeframe, as horizontal
 * lines to drag (FR-ALERT-11). An alert on a drawing is shown by its drawing.
 */
export function alertLines(
  alerts: AlertBody[] | undefined,
  instrument: string,
  tf: string,
): Drawing[] {
  const out: Drawing[] = [];
  for (const a of alerts ?? []) {
    if (a.instrument !== instrument || a.tf !== tf || a.status === 'expired' || a.condition.drawing)
      continue;
    for (const side of ['b', 'upper'] as const) {
      const o = a.condition[side];
      if (o?.kind !== 'value' || o.value === undefined) continue;
      out.push({
        id: lineId(a.id, side),
        tool: 'horizontal_line',
        anchors: [{ t: 0, p: o.value }],
        style: { color: 'series-3', width: 1, dash: true },
        text: a.name,
        z: Number.MAX_SAFE_INTEGER,
        locked: false,
        hidden: false,
        alert: { id: a.id, side },
      });
    }
  }
  return out;
}

/** An alert's settings with the threshold on side moved to price. */
export function movedAlert(a: AlertBody, side: Side, price: number): AlertSettings {
  const { id: _, status: _s, version: _v, createdAt: _c, updatedAt: _u, ...settings } = a;
  return { ...settings, condition: { ...a.condition, [side]: { kind: 'value', value: price } } };
}
