// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import type { AlertBody } from '../../api/generated/wickframe';
import { alertLines, movedAlert } from './alert-lines';

const alert = (over: Partial<AlertBody> = {}): AlertBody => ({
  id: 'a1',
  name: 'Over 100',
  instrument: 'fake:DEMO',
  tf: '1m',
  policy: 'once',
  status: 'active',
  version: 3,
  createdAt: '',
  updatedAt: '',
  condition: {
    op: 'enters_channel',
    a: { kind: 'price' },
    b: { kind: 'value', value: 100 },
    upper: { kind: 'value', value: 110 },
  },
  ...over,
});

describe('alert lines', () => {
  it('are the value thresholds of the alerts on the chart, not those on drawings', () => {
    const lines = alertLines(
      [
        alert(),
        alert({ id: 'a2', tf: '5m' }),
        alert({ id: 'a3', status: 'expired' }),
        alert({
          id: 'a4',
          condition: {
            op: 'crosses',
            a: { kind: 'price' },
            b: { kind: 'value', value: 1 },
            drawing: { layout: 'l', id: 'd' },
          },
        }),
      ],
      'fake:DEMO',
      '1m',
    );
    expect(lines.map((d) => [d.id, d.anchors[0]?.p, d.alert])).toEqual([
      ['alert:a1:b', 100, { id: 'a1', side: 'b' }],
      ['alert:a1:upper', 110, { id: 'a1', side: 'upper' }],
    ]);
  });

  it('move one threshold, keeping the rest of the settings', () => {
    const { condition, name, policy } = movedAlert(alert(), 'upper', 112.5);
    expect({ name, policy, condition }).toEqual({
      name: 'Over 100',
      policy: 'once',
      condition: {
        op: 'enters_channel',
        a: { kind: 'price' },
        b: { kind: 'value', value: 100 },
        upper: { kind: 'value', value: 112.5 },
      },
    });
    expect(movedAlert(alert(), 'b', 1)).not.toHaveProperty('version');
  });
});
