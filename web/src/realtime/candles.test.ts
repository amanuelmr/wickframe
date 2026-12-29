// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import {
  type Candle,
  CandleConnection,
  type IndicatorValues,
  PROTOCOL,
  Stitcher,
  type SummaryItem,
  wsURL,
} from './candles';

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

  test('applies a correction to an older bar once the chart has prepended it', () => {
    const { s, got } = stitcher();
    s.loaded(shown([120_000, 0]));
    s.live(bar(60_000, 'closed', 1)); // not on the chart yet
    s.shown(shown([0, 0], [60_000, 0]));
    s.live(bar(60_000, 'closed', 1));
    expect(got).toEqual([[60_000, 1, true]]);
  });

  test('forgets the bars a reload no longer shows', () => {
    const { s, got } = stitcher();
    s.loaded(shown([0, 0], [60_000, 0]));
    s.reload();
    s.loaded(shown([300_000, 0], [360_000, 0])); // after an outage, without the older bars
    s.live(bar(60_000, 'closed', 1));
    expect(got).toEqual([]);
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

  test('holds updates again while the history reloads', () => {
    const { s, got } = stitcher();
    s.loaded(shown([60_000, 0]));
    s.reload();
    s.live(bar(120_000, 'forming'));
    expect(got).toEqual([]);
    s.loaded(shown([0, 0], [60_000, 0]));
    expect(got).toEqual([[120_000, 0, false]]);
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

  test('holds indicator values with the candles and applies them like candles', () => {
    const got: string[] = [];
    let corrections = 0;
    const s = new Stitcher(
      (c, historical) => got.push(`candle ${c.t}${historical ? ' historical' : ''}`),
      (v, historical) => got.push(`${v.key} ${v.t}${historical ? ' historical' : ''}`),
      () => corrections++,
    );
    const rsi = (t: number): IndicatorValues => ({
      key: 'rsi',
      t,
      values: { rsi: 50 },
      state: 'closed',
    });
    s.live(bar(120_000, 'closed'));
    s.indicator(rsi(120_000));
    s.loaded(shown([60_000, 0], [120_000, 0]));
    s.indicator(rsi(60_000)); // the correction of a bar on the chart
    s.indicator(rsi(0)); // a bar the chart does not show
    s.live(bar(180_000, 'forming'));
    s.indicator(rsi(180_000));
    expect(got).toEqual([
      'candle 120000',
      'rsi 120000',
      'rsi 60000 historical',
      'candle 180000',
      'rsi 180000',
    ]);
    expect(corrections).toBe(0);

    s.live(bar(60_000, 'closed', 1));
    expect(corrections).toBe(1);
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
    errors = [];
    statuses = [];
    conn = new CandleConnection('ws://x/api/v1/ws');
  });

  afterEach(() => {
    conn.close();
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  /** Subscribes to a series whose history loads wait on the test. */
  let errors: string[];
  let statuses: string[];
  const series = (instrument: string, tf = '1m') => {
    const key = `${instrument}/${tf}`;
    got[key] = [];
    return conn.subscribe({
      instrument,
      tf,
      loadHistory: (to) =>
        new Promise((resolve, reject) => history.push({ sub: key, to, resolve, reject })),
      onCandle: (c) => got[key]?.push(c),
      onError: (code, message) => errors.push(`${key} ${code}: ${message}`),
      onStatus: (status) => statuses.push(`${key} ${status}`),
      onSource: (state) => statuses.push(`${key} source ${state}`),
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

  test('a summary subscribes its instruments on the same socket and hears what changed', () => {
    const items: SummaryItem[][] = [];
    series('fake:DEMO');
    const stop = conn.summarise({
      instruments: ['binance:BTCUSDT', 'kraken:XBT/USD'],
      onSummary: (i) => items.push(i),
    });
    const ws = socket();
    ws.open();
    expect(FakeSocket.all).toHaveLength(1);
    expect(ws.sent[1]).toEqual({
      type: 'subscribe',
      sub: 'c2',
      channel: 'summary',
      instruments: ['binance:BTCUSDT', 'kraken:XBT/USD'],
    });
    ws.receive({ type: 'subscribed', sub: 'c2', seq: 0 });
    const item = { instrument: 'binance:BTCUSDT', t: 60_000, c: 2, o: 1 };
    ws.receive({ type: 'summary', sub: 'c2', seq: 1, items: [item] });
    expect(items).toEqual([[item]]);
    expect(history).toHaveLength(0);

    ws.drop(1006);
    vi.runOnlyPendingTimers();
    socket().open();
    expect(socket().sent.map((m) => m.channel)).toEqual(['candles', 'summary']);
    stop();
    expect(socket().sent.at(-1)).toEqual({ type: 'unsubscribe', sub: 'c2' });
  });

  test('follows a layout on the same socket until the server ends it', () => {
    const changes: unknown[][] = [];
    const errors: string[] = [];
    conn.follow({
      layout: 'l1',
      onChange: (...c) => changes.push(c),
      onError: (code) => errors.push(code),
    });
    const ws = socket();
    ws.open();
    expect(ws.sent[0]).toEqual({ type: 'subscribe', sub: 'c1', channel: 'layout', layout: 'l1' });
    ws.receive({ type: 'subscribed', sub: 'c1', seq: 0 });
    ws.receive({ type: 'layout', sub: 'c1', seq: 1, what: 'drawings', instrument: 'fake:DEMO' });
    ws.receive({ type: 'layout', sub: 'c1', seq: 2, what: 'access' });
    expect(changes).toEqual([
      ['drawings', 'fake:DEMO'],
      ['access', undefined],
    ]);
    ws.receive({ type: 'error', sub: 'c1', code: 'not_found', message: 'gone' });
    expect(errors).toEqual(['not_found']);

    ws.drop(1006);
    vi.runOnlyPendingTimers();
    socket().open();
    expect(socket().sent).toEqual([]);
  });

  test('loads the newest history again after a backfill, holding updates meanwhile', async () => {
    series('fake:DEMO');
    const ws = socket();
    ws.open();
    subscribed(ws, 'c1', 300_000);
    history[0]?.resolve(shown([0, 0], [300_000, 0]));
    await vi.runAllTimersAsync();

    ws.receive({ type: 'backfilled', sub: 'c1', from: 60_000, to: 240_000 });
    expect(history.map((h) => h.to)).toEqual([300_000, 0]);
    ws.receive(candle('c1', bar(360_000, 'forming')));
    expect(got['fake:DEMO/1m']).toEqual([]);
    history[1]?.resolve(shown([0, 0], [60_000, 0], [120_000, 0], [180_000, 0], [300_000, 0]));
    await vi.runAllTimersAsync();
    expect(got['fake:DEMO/1m']).toEqual([expect.objectContaining(bar(360_000, 'forming'))]);
  });

  test('a correction reloads the history of a series with indicators, holding updates meanwhile', async () => {
    const values: IndicatorValues[] = [];
    got['fake:DEMO/1m'] = [];
    conn.subscribe({
      instrument: 'fake:DEMO',
      tf: '1m',
      indicators: [{ key: 'sma:length=2', id: 'sma', params: { length: 2 } }],
      loadHistory: (to) =>
        new Promise((resolve, reject) =>
          history.push({ sub: 'fake:DEMO/1m', to, resolve, reject }),
        ),
      onCandle: (c) => got['fake:DEMO/1m']?.push(c),
      onIndicator: (v) => values.push(v),
    });
    const ws = socket();
    ws.open();
    expect(ws.sent[0]).toMatchObject({
      indicators: [{ key: 'sma:length=2', id: 'sma', params: { length: 2 } }],
    });
    subscribed(ws, 'c1', 120_000);
    history[0]?.resolve(shown([60_000, 0], [120_000, 0]));
    await vi.runAllTimersAsync();

    const sma = { type: 'indicator', sub: 'c1', seq: 2, key: 'sma:length=2', state: 'closed' };
    ws.receive(candle('c1', bar(60_000, 'closed', 1)));
    ws.receive({ ...sma, t: 60_000, values: { sma: 1 } });
    expect(history.map((h) => h.to)).toEqual([120_000, 0]);
    ws.receive(candle('c1', bar(180_000, 'forming')));
    ws.receive({ ...sma, t: 180_000, values: { sma: 2 }, state: 'forming' });
    expect(values).toEqual([]);
    history[1]?.resolve(shown([60_000, 1], [120_000, 0]));
    await vi.runAllTimersAsync();
    expect(values.map((v) => v.t)).toEqual([60_000, 180_000]);
  });

  test('a backfill during the first load replaces it', async () => {
    series('fake:DEMO');
    const ws = socket();
    ws.open();
    subscribed(ws, 'c1', 300_000);
    ws.receive({ type: 'backfilled', sub: 'c1', from: 60_000, to: 240_000 });
    ws.receive(candle('c1', bar(360_000, 'forming')));
    history[0]?.resolve(shown([300_000, 0])); // late, and without the backfilled bars
    await vi.runAllTimersAsync();
    expect(got['fake:DEMO/1m']).toEqual([]);
    history[1]?.resolve(shown([60_000, 0], [300_000, 0]));
    await vi.runAllTimersAsync();
    expect(got['fake:DEMO/1m']).toEqual([expect.objectContaining(bar(360_000, 'forming'))]);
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

  test('reconnects once after 1008, and no more if that does not open', async () => {
    series('fake:DEMO');
    socket().open();
    socket().drop(1008);
    expect(FakeSocket.all).toHaveLength(2);
    socket().drop(1006);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(FakeSocket.all).toHaveLength(2);
  });

  test('a session renewed under an open socket resumes on the reconnect after 1008', () => {
    series('fake:DEMO');
    socket().open();
    socket().drop(1008);
    socket().open();
    expect(socket().sent.map((m) => m.channel)).toEqual(['candles']);
    socket().drop(1008);
    expect(FakeSocket.all).toHaveLength(3);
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
      { type: 'subscribe', sub: 'c3', channel: 'candles', instrument: 'fake:DEMO', tf: '1m' },
    ]);
  });

  test('a rate-limited subscribe is sent again after a backoff', async () => {
    series('fake:DEMO');
    const ws = socket();
    ws.open();
    ws.receive({ type: 'error', sub: 'c1', code: 'rate_limited', message: 'slow down' });
    await vi.advanceTimersByTimeAsync(499);
    expect(ws.sent).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(ws.sent.slice(1)).toEqual([
      { type: 'subscribe', sub: 'c1', channel: 'candles', instrument: 'fake:DEMO', tf: '1m' },
    ]);
    expect(errors).toEqual([]);
  });

  test('a rate-limited unsubscribe is sent again, a few times at most', async () => {
    const stop = series('fake:DEMO');
    const ws = socket();
    ws.open();
    stop();
    for (let i = 0; i < 7; i++) {
      // Each refusal comes right after the unsubscribe it refuses.
      ws.receive({ type: 'error', sub: 'c1', code: 'rate_limited', message: 'slow down' });
      await vi.advanceTimersByTimeAsync(500 * 2 ** i);
    }
    expect(ws.sent.filter((m) => m.type === 'unsubscribe')).toHaveLength(6); // the first and 5 retries
  });

  test('released ids are forgotten once an unsubscribe can no longer be refused', async () => {
    const leaving = () => conn['leaving'].size;
    series('fake:DEMO');
    socket().open();
    for (let i = 0; i < 100; i++) series(`fake:S${i}`)();
    expect(leaving()).toBe(100);
    await vi.advanceTimersByTimeAsync(4_999);
    expect(leaving()).toBe(100);
    await vi.advanceTimersByTimeAsync(1);
    expect(leaving()).toBe(0);

    // A refused unsubscribe stays until its retry has had its own window.
    series('fake:LATE')();
    socket().receive({ type: 'error', sub: 'c102', code: 'rate_limited', message: 'slow down' });
    await vi.advanceTimersByTimeAsync(500);
    expect(leaving()).toBe(1);
    await vi.advanceTimersByTimeAsync(5_000);
    expect(leaving()).toBe(0);

    series('fake:GONE')();
    socket().drop(1006);
    expect(leaving()).toBe(0);
  });

  test('a refused series shows its error instead of retrying', async () => {
    series('fake:NOPE');
    const ws = socket();
    ws.open();
    ws.receive({
      type: 'error',
      sub: 'c1',
      code: 'unknown_instrument',
      message: 'unknown instrument fake:NOPE',
    });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(errors).toEqual(['fake:NOPE/1m unknown_instrument: unknown instrument fake:NOPE']);
    expect(ws.sent).toHaveLength(1);
  });

  test('a socket that never opens stops retrying and can be retried by hand', async () => {
    series('fake:DEMO');
    for (let i = 0; i < 4; i++) {
      socket().drop(1006);
      await vi.advanceTimersByTimeAsync(30_000);
    }
    socket().drop(1006);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(FakeSocket.all).toHaveLength(5);
    expect(statuses).toEqual(['fake:DEMO/1m unreachable']);

    series('binance:BTCUSDT'); // a new chart learns at once
    expect(statuses.at(-1)).toBe('binance:BTCUSDT/1m unreachable');
    expect(FakeSocket.all).toHaveLength(5);

    conn.retry();
    expect(FakeSocket.all).toHaveLength(6);
    socket().open();
    expect(statuses.slice(-2)).toEqual(['fake:DEMO/1m connected', 'binance:BTCUSDT/1m connected']);
  });

  test('a socket that opened once keeps retrying, saying it is reconnecting', async () => {
    series('fake:DEMO');
    socket().open();
    for (let i = 0; i < 8; i++) {
      socket().drop(1006);
      await vi.advanceTimersByTimeAsync(30_000);
    }
    expect(FakeSocket.all).toHaveLength(9);
    expect(statuses).not.toContain('fake:DEMO/1m unreachable');
    expect(statuses.slice(0, 2)).toEqual(['fake:DEMO/1m connected', 'fake:DEMO/1m reconnecting']);
    socket().open();
    expect(statuses.at(-1)).toBe('fake:DEMO/1m connected');
  });

  test("passes on the state of the series' stream at the source", () => {
    series('fake:DEMO');
    const ws = socket();
    ws.open();
    subscribed(ws, 'c1', 0);
    ws.receive({ type: 'status', sub: 'c1', source: 'fake', state: 'disconnected' });
    ws.receive({ type: 'status', sub: 'c1', source: 'fake', state: 'connected' });
    ws.receive({ type: 'status', sub: 'c1', source: 'fake', state: 'disabled' });
    ws.receive({ type: 'status', sub: 'c1', source: 'fake', state: 'degraded' });
    expect(statuses.slice(1)).toEqual([
      'fake:DEMO/1m source disconnected',
      'fake:DEMO/1m source connected',
      'fake:DEMO/1m source disabled',
      'fake:DEMO/1m source disconnected',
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
