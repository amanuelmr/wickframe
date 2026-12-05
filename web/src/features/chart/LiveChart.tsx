// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import {
  type GetCandlesTf,
  getGetCandlesQueryOptions,
  getGetIndicatorSeriesQueryOptions,
  getListSourcesQueryKey,
  useListIndicators,
} from '../../api/generated/wickframe';
import { createCandleChart, type IndicatorLines } from '../../chart/engine/candle-chart';
import { CandleConnection, type IndicatorSpec, wsURL } from '../../realtime/candles';
import { type ChartIndicator, indicatorKey } from '../indicators';
import { ChartNotice, type Notice } from './ChartNotice';

// Every chart shares one socket.
let connection: CandleConnection | undefined;

export function LiveChart({
  instrument,
  tf,
  indicators = [],
}: {
  instrument: string;
  tf: GetCandlesTf;
  indicators?: ChartIndicator[];
}) {
  const el = useRef<HTMLDivElement>(null);
  const queryClient = useQueryClient();
  const [notice, setNotice] = useState<Notice | null>(null);
  const catalogue = useListIndicators({ query: { enabled: indicators.length > 0 } }).data;
  // A new list is an equal one after every render, so the chart is rebuilt
  // only when this changes.
  const listed = JSON.stringify(indicators);
  useEffect(() => {
    if (!el.current) return;
    const specs: IndicatorSpec[] = (JSON.parse(listed) as ChartIndicator[]).map((ind) => ({
      key: indicatorKey(ind),
      ...ind,
    }));
    // The chart waits for the catalogue, and draws no unknown indicator.
    if (specs.length > 0 && !catalogue) return;
    const lines: IndicatorLines[] = [];
    for (const spec of specs) {
      const d = catalogue?.indicators.find((d) => d.id === spec.id);
      if (!d) continue;
      lines.push({
        key: spec.key,
        outputs: d.outputs.map((o) => o.id),
        pane: d.pane,
        levels: d.levels,
        ...(d.range && { range: d.range as [number, number] }),
      });
    }
    const drawn = specs.filter((s) => lines.some((l) => l.key === s.key));
    setNotice(null);
    const chart = createCandleChart(el.current, lines);
    connection ??= new CandleConnection(wsURL());
    const stop = connection.subscribe({
      instrument,
      tf,
      indicators: drawn,
      loadHistory: async (to, signal) => {
        const request = { request: { signal } };
        const [page, ...series] = await Promise.all([
          queryClient.fetchQuery(
            getGetCandlesQueryOptions({ instrument, tf, to, limit: 2000 }, request),
          ),
          ...drawn.map((s) =>
            queryClient.fetchQuery(
              getGetIndicatorSeriesQueryOptions(
                s.id,
                { instrument, tf, to, limit: 2000, params: JSON.stringify(s.params) },
                request,
              ),
            ),
          ),
        ]);
        chart.setData(page.bars);
        for (const [i, s] of drawn.entries()) chart.setIndicator(s.key, series[i]?.points ?? []);
        return page.bars;
      },
      onCandle: (c, historical) => chart.update(c, historical),
      onIndicator: (v, historical) => chart.updateIndicator(v.key, v, historical),
      onError: (_, message) => setNotice({ kind: 'error', message }),
      onStatus: (status) => {
        setNotice(status === 'unreachable' ? { kind: 'unreachable' } : null);
        // The sources may have failed to load while the server was away.
        if (status === 'connected')
          void queryClient.invalidateQueries({ queryKey: getListSourcesQueryKey() });
      },
    });
    return () => {
      stop();
      chart.destroy();
    };
  }, [instrument, tf, listed, catalogue, queryClient]);
  return (
    <div className="relative h-[70vh] w-full">
      <div ref={el} className="h-full w-full" />
      {notice && <ChartNotice notice={notice} onRetry={() => connection?.retry()} />}
    </div>
  );
}
