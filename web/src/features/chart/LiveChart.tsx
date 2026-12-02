// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import {
  type GetCandlesTf,
  getGetCandlesQueryOptions,
  getListSourcesQueryKey,
} from '../../api/generated/wickframe';
import { createCandleChart } from '../../chart/engine/candle-chart';
import { CandleConnection, wsURL } from '../../realtime/candles';
import { ChartNotice, type Notice } from './ChartNotice';

// Every chart shares one socket.
let connection: CandleConnection | undefined;

export function LiveChart({ instrument, tf }: { instrument: string; tf: GetCandlesTf }) {
  const el = useRef<HTMLDivElement>(null);
  const queryClient = useQueryClient();
  const [notice, setNotice] = useState<Notice | null>(null);
  useEffect(() => {
    if (!el.current) return;
    setNotice(null);
    const chart = createCandleChart(el.current);
    connection ??= new CandleConnection(wsURL());
    const stop = connection.subscribe({
      instrument,
      tf,
      loadHistory: async (to, signal) => {
        const params = { instrument, tf, to, limit: 2000 };
        const page = await queryClient.fetchQuery(
          getGetCandlesQueryOptions(params, { request: { signal } }),
        );
        chart.setData(page.bars);
        return page.bars;
      },
      onCandle: (c, historical) => chart.update(c, historical),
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
  }, [instrument, tf, queryClient]);
  return (
    <div className="relative h-[70vh] w-full">
      <div ref={el} className="h-full w-full" />
      {notice && <ChartNotice notice={notice} onRetry={() => connection?.retry()} />}
    </div>
  );
}
