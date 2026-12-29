// SPDX-License-Identifier: AGPL-3.0-only

export const PROTOCOL = 'wickframe.v1';

export interface Candle {
  t: number;
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  state: 'forming' | 'closed';
  rev: number;
}

/** The values of one of a subscription's indicators for a bar. */
export interface IndicatorValues {
  key: string;
  t: number;
  /** Each output by id, null during warm-up. */
  values: Record<string, number | null>;
  state: 'forming' | 'closed';
}

/** An indicator listed on a subscription, under a key unique in it. */
export interface IndicatorSpec {
  key: string;
  id: string;
  params: Record<string, unknown>;
}

/**
 * Joins history with live updates: updates are held until the history has
 * loaded, then those at or after its last bar are applied, and older ones only
 * if they correct a bar on the chart. Indicator values are applied the same
 * way, for the newest bar or as the correction of a bar on the chart; a
 * correction changes them for the bars after it too, so onCorrection may
 * reload the history.
 */
export class Stitcher {
  private held: (Candle | IndicatorValues)[] | null = [];
  private lastT = Number.NEGATIVE_INFINITY;
  private readonly revs = new Map<number, number>();

  /** apply gets historical true for a correction to a bar before the newest one. */
  constructor(
    private readonly apply: (c: Candle, historical: boolean) => void,
    private readonly applyIndicator: (v: IndicatorValues, historical: boolean) => void = () => {},
    private readonly onCorrection: () => void = () => {},
  ) {}

  indicator(v: IndicatorValues): void {
    if (this.held) this.held.push(v);
    else if (v.t >= this.lastT) this.applyIndicator(v, false);
    else if (this.revs.has(v.t)) this.applyIndicator(v, true);
  }

  live(c: Candle): void {
    if (this.held) {
      this.held.push(c);
      return;
    }
    const shown = this.revs.get(c.t);
    if (c.t > this.lastT || (c.t === this.lastT && c.rev >= (shown ?? 0))) {
      this.lastT = c.t;
      this.revs.set(c.t, c.rev);
      this.apply(c, false);
    } else if (shown !== undefined && c.rev > shown) {
      this.revs.set(c.t, c.rev);
      this.apply(c, true);
      this.onCorrection();
    }
  }

  /** Holds updates again until the history is loaded anew. */
  reload(): void {
    this.held ??= [];
  }

  /** Marks bars older than the history, prepended to the chart, as shown. */
  shown(bars: { t: number; rev: number }[]): void {
    for (const b of bars) if (!this.revs.has(b.t)) this.revs.set(b.t, b.rev);
  }

  /** Marks the history, oldest bar first, as loaded and as all the bars shown. */
  loaded(bars: { t: number; rev: number }[]): void {
    this.revs.clear();
    for (const b of bars) this.revs.set(b.t, b.rev);
    this.lastT = bars.at(-1)?.t ?? Number.NEGATIVE_INFINITY;
    const held = this.held ?? [];
    this.held = null;
    for (const m of held) {
      if ('key' in m) this.indicator(m);
      else this.live(m);
    }
  }
}

export interface SeriesOptions {
  instrument: string;
  tf: string;
  /** Indicators computed by the server and sent with each candle. */
  indicators?: IndicatorSpec[];
  /** How the indicators' bars are adjusted for corporate actions; raw when absent. */
  adjust?: string | undefined;
  /**
   * Loads and shows the closed bars up to lastClosedT, or the newest if it is
   * 0, with the indicators' series, after every subscribe, after the server
   * backfills a gap, and after a correction when there are indicators. Resolves to the
   * bars the chart then shows, oldest first, which may include older ones it kept.
   */
  loadHistory(lastClosedT: number, signal: AbortSignal): Promise<{ t: number; rev: number }[]>;
  onCandle(c: Candle, historical: boolean): void;
  /** Gets historical true for the correction of a value before the newest one. */
  onIndicator?(v: IndicatorValues, historical: boolean): void;
  /** Gets the server's refusal of this series, such as unknown_instrument. */
  onError?(code: string, message: string): void;
  /**
   * Hears when the socket is lost and reconnecting, when the server cannot be reached,
   * and when it can again.
   */
  onStatus?(status: 'connected' | 'reconnecting' | 'unreachable'): void;
  /** Hears when the source's stream of this series goes down, and when it is back. */
  onSource?(state: SourceState): void;
}

/** The state of a series' stream at its source. */
export type SourceState = 'connected' | 'disconnected' | 'disabled';

/** The state the server sent, where one this client does not know means disconnected. */
export function sourceState(state: string | undefined): SourceState {
  if (state === 'disabled') return state;
  return state === undefined || state === 'connected' ? 'connected' : 'disconnected';
}

/** A summary of an instrument: its newest 1m bar's open time and close, and its day's open. */
export interface SummaryItem {
  instrument: string;
  t?: number;
  c?: number;
  /** The open of its first 1m bar since 00:00 UTC, null until the server knows it. */
  o: number | null;
  state?: string;
  /** While c is the close of a stored bar rather than a live one, when that bar closed. */
  seed?: number;
}

export interface SummaryOptions {
  instruments: string[];
  /** Gets the instruments that changed, at most once a second. */
  onSummary(items: SummaryItem[]): void;
  onStatus?(status: 'connected' | 'reconnecting' | 'unreachable'): void;
  onError?(code: string, message: string): void;
}

export interface LayoutOptions {
  layout: string;
  /** Gets what changed: the layout, its drawings on an instrument, or who may see it. */
  onChange(what: 'layout' | 'drawings' | 'access', instrument?: string): void;
  onStatus?(status: 'connected' | 'reconnecting' | 'unreachable'): void;
  /** not_found when the layout is deleted or no longer shared with the user. */
  onError?(code: string, message: string): void;
}

type Options = SeriesOptions | SummaryOptions | LayoutOptions;

const isSeries = (o: Options): o is SeriesOptions => 'loadHistory' in o;
const isLayout = (o: Options): o is LayoutOptions => 'layout' in o;

/** Unsubscribes a series when called. */
export interface Series {
  (): void;
  /** Marks older bars the chart has prepended as shown, so their corrections apply. */
  shown(bars: { t: number; rev: number }[]): void;
}

interface Subscription {
  id: string;
  opts: Options;
  stitch?: Stitcher | undefined;
  history?: AbortController;
  retry?: ReturnType<typeof setTimeout>;
  failures: number;
}

const backoff = { base: 500, max: 30_000 };

const delay = (failures: number) =>
  Math.random() * Math.min(backoff.max, backoff.base * 2 ** failures);

// A socket that has never opened after this many tries is most likely refused
// (for example by the Origin check), so retrying waits for the user.
const maxAttemptsBeforeOpen = 5;
// Retries of a rate-limited unsubscribe.
const maxUnsubscribeRetries = 5;
// The server refuses an unsubscribe at once and says nothing on success, so
// one not refused within this window has succeeded.
const unsubscribeAnswerWindow = 5_000;

/**
 * One WebSocket for any number of series. It reconnects with backoff when the
 * socket closes, and then subscribes every series again.
 */
export class CandleConnection {
  private ws?: WebSocket;
  private readonly subs = new Map<string, Subscription>();
  // Ids whose unsubscribe may still be refused, until their answer window ends.
  private readonly leaving = new Map<
    string,
    { tries: number; timer: ReturnType<typeof setTimeout> }
  >();
  private next = 0;
  private failures = 0;
  private reconnect?: ReturnType<typeof setTimeout>;
  private closed = false;
  private everOpened = false;
  private unreachable = false;
  private signedOut = false;

  constructor(private readonly url: string) {}

  /** Streams a series until the returned function is called, which unsubscribes it. */
  subscribe(opts: SeriesOptions): Series {
    const sub: Subscription = { id: this.newID(), opts, failures: 0 };
    this.add(sub);
    return Object.assign(() => this.unsubscribe(sub), {
      shown: (bars: { t: number; rev: number }[]) => sub.stitch?.shown(bars),
    });
  }

  /** Streams summaries of instruments until the returned function is called. */
  summarise(opts: SummaryOptions): () => void {
    const sub: Subscription = { id: this.newID(), opts, failures: 0 };
    this.add(sub);
    return () => this.unsubscribe(sub);
  }

  /** Follows changes to a layout until the returned function is called. */
  follow(opts: LayoutOptions): () => void {
    const sub: Subscription = { id: this.newID(), opts, failures: 0 };
    this.add(sub);
    return () => this.unsubscribe(sub);
  }

  /** Tries again after the server was found unreachable. */
  retry(): void {
    if (!this.unreachable) return;
    this.unreachable = false;
    this.failures = 0;
    this.connect();
  }

  /** Closes the socket for good. */
  close(): void {
    this.closed = true;
    clearTimeout(this.reconnect);
    for (const sub of this.subs.values()) this.drop(sub);
    this.subs.clear();
    this.forgetLeaving();
    this.ws?.close(1000);
  }

  private add(sub: Subscription): void {
    this.subs.set(sub.id, sub);
    if (this.unreachable) sub.opts.onStatus?.('unreachable');
    else if (!this.ws) this.connect();
    else if (this.ws.readyState === WebSocket.OPEN) this.sendSubscribe(sub);
  }

  private newID(): string {
    this.next++;
    return `c${this.next}`;
  }

  private unsubscribe(sub: Subscription): void {
    if (!this.subs.delete(sub.id)) return;
    this.drop(sub);
    this.leave(sub.id);
  }

  private leave(id: string, tries = 0): void {
    clearTimeout(this.leaving.get(id)?.timer);
    const timer = setTimeout(() => this.leaving.delete(id), unsubscribeAnswerWindow);
    this.leaving.set(id, { tries, timer });
    this.send({ type: 'unsubscribe', sub: id });
  }

  private forgetLeaving(): void {
    for (const { timer } of this.leaving.values()) clearTimeout(timer);
    this.leaving.clear();
  }

  private drop(sub: Subscription): void {
    sub.history?.abort();
    clearTimeout(sub.retry);
    sub.stitch = undefined;
  }

  private connect(): void {
    const ws = new WebSocket(this.url, PROTOCOL);
    this.ws = ws;
    ws.onopen = () => {
      this.everOpened = true;
      this.signedOut = false;
      for (const sub of this.subs.values()) {
        sub.opts.onStatus?.('connected');
        this.sendSubscribe(sub);
      }
    };
    ws.onmessage = (e: MessageEvent<string>) => this.receive(e.data);
    ws.onclose = (e: CloseEvent) => {
      for (const sub of this.subs.values()) this.drop(sub);
      this.forgetLeaving();
      // 1008 ends a session that was signed out, or renewed as when the user
      // confirms who they are. One reconnect tells which: if it does not open,
      // the user must sign in again, which a retry cannot do.
      if (this.closed || this.signedOut) return;
      if (e.code === 1008) {
        this.signedOut = true;
        this.connect();
        return;
      }
      if (!this.everOpened && this.failures + 1 >= maxAttemptsBeforeOpen) {
        this.unreachable = true;
        for (const sub of this.subs.values()) sub.opts.onStatus?.('unreachable');
        return;
      }
      if (this.everOpened)
        for (const sub of this.subs.values()) sub.opts.onStatus?.('reconnecting');
      this.reconnect = setTimeout(() => this.connect(), delay(this.failures));
      this.failures++;
    };
  }

  private send(msg: object): void {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify(msg));
  }

  private sendSubscribe(sub: Subscription): void {
    const o = sub.opts;
    if (isLayout(o)) {
      this.send({ type: 'subscribe', sub: sub.id, channel: 'layout', layout: o.layout });
      return;
    }
    this.send(
      isSeries(o)
        ? {
            type: 'subscribe',
            sub: sub.id,
            channel: 'candles',
            instrument: o.instrument,
            tf: o.tf,
            indicators: o.indicators,
            adjust: o.adjust,
          }
        : { type: 'subscribe', sub: sub.id, channel: 'summary', instruments: o.instruments },
    );
  }

  private receive(data: string): void {
    let msg: {
      type?: string;
      sub?: string;
      lastClosedT?: number;
      state?: string;
      code?: string;
      message?: string;
      items?: SummaryItem[];
      what?: 'layout' | 'drawings' | 'access';
      instrument?: string;
    } | null;
    try {
      msg = JSON.parse(data);
    } catch {
      console.warn('wickframe: skipped a malformed WebSocket message', data);
      return;
    }
    if (msg?.type === 'error' && msg.sub !== undefined && this.leaving.has(msg.sub)) {
      this.retryUnsubscribe(msg.sub, msg.code);
      return;
    }
    // Updates may still arrive for a series just unsubscribed.
    const sub = msg?.sub === undefined ? undefined : this.subs.get(msg.sub);
    if (!sub) return;
    const opts = sub.opts;
    if (msg?.type === 'layout' && isLayout(opts)) {
      opts.onChange(msg.what ?? 'layout', msg.instrument);
    } else if (msg?.type === 'summary' && !isSeries(opts) && !isLayout(opts)) {
      opts.onSummary(msg.items ?? []);
    } else if (msg?.type === 'subscribed' && !isSeries(opts)) {
      this.failures = 0;
    } else if (msg?.type === 'subscribed' && isSeries(opts)) {
      this.failures = 0;
      const stitch = new Stitcher(
        opts.onCandle,
        (v, historical) => opts.onIndicator?.(v, historical),
        () => {
          if (!opts.indicators?.length) return;
          stitch.reload();
          this.load(sub, opts, stitch, 0);
        },
      );
      sub.stitch = stitch;
      this.load(sub, opts, stitch, msg.lastClosedT ?? 0);
    } else if (msg?.type === 'backfilled' && sub.stitch && isSeries(opts)) {
      // The recovered bars are older than the newest shown, which the chart
      // cannot insert, so the whole history is loaded again, and with it the
      // indicator series the server has replayed over them.
      sub.stitch.reload();
      this.load(sub, opts, sub.stitch, 0);
    } else if (msg?.type === 'status' && isSeries(opts)) {
      opts.onSource?.(sourceState(msg.state));
    } else if (msg?.type === 'candle') {
      sub.stitch?.live(msg as Candle);
    } else if (msg?.type === 'indicator') {
      sub.stitch?.indicator(msg as IndicatorValues);
    } else if (msg?.type === 'error' && msg.code === 'rate_limited') {
      sub.retry = setTimeout(() => {
        if (this.subs.get(sub.id) === sub) this.sendSubscribe(sub);
      }, delay(sub.failures));
      sub.failures++;
    } else if (msg?.type === 'error') {
      // The server ended it, so a reconnect does not subscribe it again.
      if (isLayout(opts) && msg.code === 'not_found') this.subs.delete(sub.id);
      sub.opts.onError?.(msg.code ?? 'error', msg.message ?? '');
    }
  }

  private load(
    sub: Subscription,
    opts: SeriesOptions,
    stitch: Stitcher,
    lastClosedT: number,
  ): void {
    sub.history?.abort();
    const history = new AbortController();
    sub.history = history;
    opts.loadHistory(lastClosedT, history.signal).then(
      (bars) => {
        if (history.signal.aborted) return;
        sub.failures = 0;
        stitch.loaded(bars);
      },
      () => {
        if (history.signal.aborted) return;
        // Only this series starts over, under a new id, so a refused
        // unsubscribe of the old one cannot collide with it.
        sub.retry = setTimeout(() => {
          if (!this.subs.delete(sub.id)) return;
          this.leave(sub.id);
          sub.id = this.newID();
          this.subs.set(sub.id, sub);
          this.sendSubscribe(sub);
        }, delay(sub.failures));
        sub.failures++;
      },
    );
  }

  private retryUnsubscribe(id: string, code: string | undefined): void {
    const entry = this.leaving.get(id);
    if (!entry) return;
    clearTimeout(entry.timer);
    if (code !== 'rate_limited' || entry.tries >= maxUnsubscribeRetries) {
      this.leaving.delete(id);
      return;
    }
    // Kept through the backoff, then sent again with a new answer window.
    const waiting = {
      tries: entry.tries + 1,
      timer: setTimeout(() => {
        if (this.leaving.get(id) === waiting) this.leave(id, waiting.tries);
      }, delay(entry.tries)),
    };
    this.leaving.set(id, waiting);
  }
}

let shared: CandleConnection | undefined;

/** The page's one connection, opened on first use. */
export function sharedConnection(): CandleConnection {
  shared ??= new CandleConnection(wsURL());
  return shared;
}

export function wsURL(loc: Location = window.location): string {
  return `${loc.protocol === 'https:' ? 'wss' : 'ws'}://${loc.host}/api/v1/ws`;
}
