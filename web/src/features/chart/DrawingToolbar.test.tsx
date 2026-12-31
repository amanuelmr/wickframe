// SPDX-License-Identifier: AGPL-3.0-only

import { fireEvent, render, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import type { Drawing } from '../../chart/drawings/drawing';
import type { DrawingLayer } from '../../chart/drawings/layer';
import { DrawingToolbar } from './DrawingToolbar';

const line: Drawing = {
  id: 'd1',
  tool: 'trend_line',
  anchors: [
    { t: Date.UTC(2027, 0, 4, 9, 0), p: 100 },
    { t: Date.UTC(2027, 0, 4, 10, 30), p: 110 },
  ],
  style: { color: 'ink', width: 1, dash: false },
  z: 0,
  locked: false,
  hidden: false,
};

const shown = (d: Drawing) => {
  const layer = { selection: () => d, edit: vi.fn() };
  const { container } = render(
    <DrawingToolbar
      layer={layer as unknown as DrawingLayer}
      state={{ placing: null, selected: d, hidden: 0 }}
    />,
  );
  const details = container.querySelector('details') as HTMLDetailsElement;
  details.open = true;
  fireEvent(details, new Event('toggle'));
  return { layer, form: within(details) };
};

it('moves a drawing to typed prices and UTC times, without dragging (WCAG 2.5.7)', () => {
  const { layer, form } = shown(line);
  const prices = form.getAllByLabelText('Price');
  const times = form.getAllByLabelText('Time (UTC)');
  expect((times[1] as HTMLInputElement).value).toBe('2027-01-04T10:30');
  fireEvent.change(prices[0] as HTMLElement, { target: { value: '95.5' } });
  fireEvent.change(times[1] as HTMLElement, { target: { value: '2027-01-05T08:00:00' } });
  fireEvent.click(form.getByRole('button', { name: 'Move' }));
  expect(layer.edit).toHaveBeenCalledWith('d1', {
    anchors: [
      { t: Date.UTC(2027, 0, 4, 9, 0), p: 95.5 },
      { t: Date.UTC(2027, 0, 5, 8, 0), p: 110 },
    ],
  });
});

it('moves an alert line to a typed price, its time kept', () => {
  const alert = {
    ...line,
    id: 'a1',
    tool: 'horizontal_line' as const,
    anchors: [{ t: 0, p: 70 }],
    alert: { id: 'x', side: 'b' as const },
  };
  const { layer, form } = shown(alert);
  expect(form.queryByLabelText('Time (UTC)')).toBeNull();
  fireEvent.change(form.getByLabelText('Price'), { target: { value: '72' } });
  fireEvent.click(form.getByRole('button', { name: 'Move' }));
  expect(layer.edit).toHaveBeenCalledWith('a1', { anchors: [{ t: 0, p: 72 }] });
});
