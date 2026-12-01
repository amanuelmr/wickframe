// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import { type Candle, CandleConnection, PROTOCOL, Stitcher, wsURL } from './candles';

const bar = (t: number, state: Candle['state'] = 'closed', rev = 0): Candle => ({
  t,
  o: 1,
  h: 2,
  l: 1,
  c: 2,
  v: 0,
  state,
  rev,
});

const shown = (...bars: [number, number][]) => bars.map(([t, rev]) => ({ t, rev }));

describe('Stitcher', () => {
  const stitcher = () => {
    const got: [number, number, boolean][] = [];
    const s = new Stitcher((c, historical) => got.push([c.t, c.rev, historical]));
    return { s, got };
  };

  test('holds updates that arrive before the history, then applies those at or after its last bar', () => {
    const { s, got } = stitcher();
    s.live(bar(120_000, 'forming'));
    s.live(bar(0, 'closed')); // older than the last history bar, and no correction
    s.live(bar(180_000, 'forming'));
    expect(got).toEqual([]);

    s.loaded(shown([60_000, 0], [120_000, 0]));
    expect(got).toEqual([
      [120_000, 0, false],
      [180_000, 0, false],
    ]);
  });

  test('drops a later update that is older than the last history bar', () => {
    const { s, got } = stitcher();
    s.loaded(shown([60_000, 0], [120_000, 0]));
    s.live(bar(60_000, 'closed'));
    s.live(bar(180_000, 'forming'));
    expect(got).toEqual([[180_000, 0, false]]);
  });

  test('applies a correction to any bar the chart shows, held or live', () => {
    const { s, got } = stitcher();
    s.live(bar(60_000, 'closed', 1)); // held until the history arrives
    s.loaded(shown([0, 0], [60_000, 0], [120_000, 0]));
    s.live(bar(180_000, 'forming'));
    s.live(bar(0, 'closed', 2));
    s.live(bar(120_000, 'closed', 1));
    expect(got).toEqual([
      [60_000, 1, true],
      [180_000, 0, false],
      [0, 2, true],
      [120_000, 1, true],
    ]);
  });

  test('ignores a correction the chart already has or a bar it does not show', () => {
    const { s, got } = stitcher();
    s.live(bar(60_000, 'closed', 1)); // the history already has rev 2
    s.live(bar(120_000, 'closed', 1)); // the newest bar too
    s.loaded(shown([60_000, 2], [120_000, 2]));
    s.live(bar(0, 'closed', 5)); // before the first bar shown
    s.live(bar(60_000, 'closed', 2));
    expect(got).toEqual([]);
  });

  test('applies every update after an empty history', () => {
    const { s, got } = stitcher();
    s.live(bar(0, 'forming'));
    s.loaded([]);
    s.live(bar(60_000, 'forming'));
    expect(got).toEqual([
      [0, 0, false],
      [60_000, 0, false],
    ]);
  });
});

class FakeSocket {
  static readonly OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 0;
  sent: Record<string, unknown>[] = [];
  closedWith?: number;
  onopen?: () => void;
  onmessage?: (e: { data: string }) => void;
  onclose?: (e: { code: number }) => void;
  constructor(
    readonly url: string,
    readonly protocol: string,
  ) {
    FakeSocket.all.push(this);
  }
  open() {
    this.readyState = FakeSocket.OPEN;
    this.onopen?.();
  }
  send(data: string) {
    this.sent.push(JSON.parse(data));
  }
  close(code: number) {
    this.closedWith = code;
    this.readyState = 3;
    this.onclose?.({ code });
  }
  drop(code: number) {
    this.readyState = 3;
    this.onclose?.({ code });
  }
  receive(msg: object) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
}

describe('CandleConnection', () => {
  let conn: CandleConnection;
  let history: {
    sub: string;
    to: number;
    resolve: (bars: { t: number; rev: number }[]) => void;
    reject: () => void;
  }[];
  let got: Record<string, Candle[]>;

  beforeEach(() => {
    vi.stubGlobal('WebSocket', FakeSocket);
    vi.useFakeTimers();
    vi.spyOn(Math, 'random').mockReturnValue(1);
    FakeSocket.all = [];
    history = [];
    got = {};
    conn = new CandleConnection('ws://x/api/v1/ws');
  });

  afterEach(() => {
    conn.close();
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  /** Subscribes to a series whose history loads wait on the test. */
  const series = (instrument: string, tf = '1m') => {
    const key = `${instrument}/${tf}`;
    got[key] = [];
    return conn.subscribe({
      instrument,
      tf,
      loadHistory: (to) =>
        new Promise((resolve, reject) => history.push({ sub: key, to, resolve, reject })),
      onCandle: (c) => got[key]?.push(c),
    });
  };
  const socket = (i = -1) => FakeSocket.all.at(i) as FakeSocket;
  const subscribed = (ws: FakeSocket, sub: string, lastClosedT: number) =>
    ws.receive({ type: 'subscribed', sub, seq: 0, lastClosedT });
  const candle = (sub: string, c: Candle) => ({ type: 'candle', sub, seq: 1, ...c });

  test('subscribes, loads history up to lastClosedT, then applies the held updates', async () => {
    series('fake:DEMO');
    const ws = socket();
    expect(ws.protocol).toBe(PROTOCOL);
    ws.open();
    expect(ws.sent).toEqual([
      { type: 'subscribe', sub: 'c1', channel: 'candles', instrument: 'fake:DEMO', tf: '1m' },
    ]);
    subscribed(ws, 'c1', 60_000);
    expect(history.map((h) => h.to)).toEqual([60_000]);

    ws.receive(candle('c1', bar(120_000, 'forming')));
    expect(got['fake:DEMO/1m']).toEqual([]);
    history[0]?.resolve(shown([0, 0], [60_000, 0]));
    await vi.runAllTimersAsync();
    expect(got['fake:DEMO/1m']).toEqual([expect.objectContaining(bar(120_000, 'forming'))]);
  });

  test('switching series unsubscribes on the same socket', async () => {
    const stopDemo = series('fake:DEMO');
    const ws = socket();
    ws.open();
    subscribed(ws, 'c1', 0);
    history[0]?.resolve([]);
    await vi.runAllTimersAsync();

    stopDemo();
    series('binance:BTCUSDT', '1h');
    expect(FakeSocket.all).toHaveLength(1);
    expect(ws.sent.slice(1)).toEqual([
      { type: 'unsubscribe', sub: 'c1' },
      { type: 'subscribe', sub: 'c2', channel: 'candles', instrument: 'binance:BTCUSDT', tf: '1h' },
    ]);
    // A late update for the old series is ignored.
    ws.receive(candle('c1', bar(60_000, 'forming')));
    expect(got['fake:DEMO/1m']).toEqual([]);
  });

  test('logs and skips a malformed message', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    series('fake:DEMO');
    const ws = socket();
    ws.open();
    subscribed(ws, 'c1', 60_000);
    ws.onmessage?.({ data: '{"type":"candle",' });
    ws.onmessage?.({ data: 'null' });
    history[0]?.resolve(shown([60_000, 0]));
    ws.receive(candle('c1', bar(120_000, 'forming')));
    await vi.runAllTimersAsync();

    expect(warn).toHaveBeenCalledOnce();
    expect(got['fake:DEMO/1m']).toEqual([expect.objectContaining(bar(120_000, 'forming'))]);
  });

  test.each([1013, 1011, 1006])(
    'reconnects after close code %i and resubscribes every series',
    async (code) => {
      series('fake:DEMO');
      series('binance:BTCUSDT', '1h');
      socket().open();
      socket().drop(code);

      await vi.advanceTimersByTimeAsync(499);
      expect(FakeSocket.all).toHaveLength(1);
      await vi.advanceTimersByTimeAsync(1);
      expect(FakeSocket.all).toHaveLength(2);

      socket().open();
      expect(socket().sent.map((m) => m.sub)).toEqual(['c1', 'c2']);
      subscribed(socket(), 'c1', 120_000);
      expect(history.map((h) => h.to)).toEqual([120_000]);
    },
  );

  test('backs off longer after each failed attempt', async () => {
    series('fake:DEMO');
    for (const wait of [500, 1000, 2000]) {
      socket().drop(1006);
      await vi.advanceTimersByTimeAsync(wait - 1);
      const before = FakeSocket.all.length;
      await vi.advanceTimersByTimeAsync(1);
      expect(FakeSocket.all.length).toBe(before + 1);
    }
  });

  test('does not reconnect after 1008 or after close', async () => {
    series('fake:DEMO');
    socket().drop(1008);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(FakeSocket.all).toHaveLength(1);
  });

  test('a history failure starts only that series over', async () => {
    series('fake:DEMO');
    series('binance:BTCUSDT', '1h');
    const ws = socket();
    ws.open();
    subscribed(ws, 'c1', 0);
    subscribed(ws, 'c2', 0);
    history[0]?.reject();
    await vi.advanceTimersByTimeAsync(500);
    expect(ws.closedWith).toBeUndefined();
    expect(ws.sent.slice(2)).toEqual([
      { type: 'unsubscribe', sub: 'c1' },
      { type: 'subscribe', sub: 'c1', channel: 'candles', instrument: 'fake:DEMO', tf: '1m' },
    ]);
  });

  test('close closes normally without reconnecting', async () => {
    series('fake:DEMO');
    conn.close();
    expect(socket().closedWith).toBe(1000);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(FakeSocket.all).toHaveLength(1);
  });
});

test('uses wss on https pages', () => {
  expect(wsURL({ protocol: 'https:', host: 'charts.example' } as Location)).toBe(
    'wss://charts.example/api/v1/ws',
  );
  expect(wsURL({ protocol: 'http:', host: '127.0.0.1:7317' } as Location)).toBe(
    'ws://127.0.0.1:7317/api/v1/ws',
  );
});
