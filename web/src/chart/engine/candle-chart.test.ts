// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, describe, expect, it } from 'vitest';
import { chartTheme } from './candle-chart';

describe('chartTheme', () => {
  afterEach(() => document.documentElement.removeAttribute('style'));

  it('reads the chart colours from the design tokens', () => {
    const root = document.documentElement.style;
    root.setProperty('--chart-background', '#14171b');
    root.setProperty('--chart-up', '#2fb67c');
    root.setProperty('--chart-down', '#ef5b5b');

    const t = chartTheme();

    expect(t.chart.layout.background.color).toBe('#14171b');
    expect(t.candles.upColor).toBe('#2fb67c');
    expect(t.candles.wickDownColor).toBe('#ef5b5b');
  });

  it('falls back to the light tokens when no styles are loaded', () => {
    const t = chartTheme();

    expect(t.chart.layout.background.color).toBe('#ffffff');
    expect(t.candles.upColor).toBe('#12945c');
    expect(t.level).toBe('#585f67');
  });
});
