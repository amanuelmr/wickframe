// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef } from 'react';
import { type GetCandlesTf, getGetCandlesQueryOptions } from '../../api/generated/wickframe';
import { createCandleChart } from '../../chart/engine/candle-chart';
import { CandleConnection, wsURL } from '../../realtime/candles';

// Every chart shares one socket.
let connection: CandleConnection | undefined;

export function LiveChart({ instrument, tf }: { instrument: string; tf: GetCandlesTf }) {
  const el = useRef<HTMLDivElement>(null);
  const queryClient = useQueryClient();
  useEffect(() => {
    if (!el.current) return;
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
    });
    return () => {
      stop();
      chart.destroy();
    };
  }, [instrument, tf, queryClient]);
  return <div ref={el} className="h-[70vh] w-full" />;
}
