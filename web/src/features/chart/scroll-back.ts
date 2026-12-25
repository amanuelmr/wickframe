// SPDX-License-Identifier: AGPL-3.0-only

/** A page of bars older than those shown, with where the next one ends. */
export interface OlderPage {
  nextTo?: number | undefined;
  complete: boolean;
}

const retryPause = 5_000;

/** start: the view is at the oldest bar, and the server has none older. */
export type ScrollBackState = 'idle' | 'loading' | 'capped' | 'start';

export interface ScrollBackOptions<P extends OlderPage> {
  /** Loads at most limit bars up to to, inclusive. */
  load(to: number, limit: number, signal: AbortSignal): Promise<P>;
  /** Shows a loaded page before the bars shown. */
  prepend(page: P): void;
  /** Whether the view is near the oldest bar shown. */
  nearStart(): boolean;
  /** How many bars are shown. */
  count(): number;
  onState(state: ScrollBackState): void;
  /** The most bars to load (NFR-PERF-02). */
  maxBars: number;
  pageSize: number;
}

/**
 * Loads older bars while the view is near the oldest one (FR-DATA-05), one page at a time,
 * following each page's nextTo until the history is complete, even through short or empty
 * pages. It stops once maxBars are shown rather than drop any.
 */
export class ScrollBack<P extends OlderPage> {
  private next: number | undefined;
  private complete = true;
  private paused = true;
  private loading?: AbortController | undefined;
  private retryAt = 0;

  constructor(private readonly opts: ScrollBackOptions<P>) {}

  /** Stops loading, aborting a load in flight, until resume. */
  pause(): void {
    this.paused = true;
    if (!this.loading) return;
    this.loading.abort();
    this.loading = undefined;
    this.opts.onState('idle');
  }

  /**
   * Loads again when the view nears the oldest bar. from, when given, is where the older
   * history starts: the nextTo and historyComplete of the newest page.
   */
  resume(from?: { nextTo?: number | undefined; complete: boolean }): void {
    if (from) {
      this.next = from.nextTo;
      this.complete = from.complete || from.nextTo === undefined;
    }
    this.paused = false;
    this.check();
  }

  /** Loads the next older page if the view is near the oldest bar; call it when the view changes. */
  check(): void {
    if (this.paused || this.loading) return;
    if (this.complete || this.next === undefined) {
      this.opts.onState(this.opts.nearStart() ? 'start' : 'idle');
      return;
    }
    if (Date.now() < this.retryAt) return;
    const room = this.opts.maxBars - this.opts.count();
    if (room <= 0) {
      this.opts.onState('capped');
      return;
    }
    if (this.opts.nearStart()) void this.loadPage(this.next, Math.min(this.opts.pageSize, room));
  }

  private async loadPage(to: number, limit: number): Promise<void> {
    const loading = new AbortController();
    this.loading = loading;
    this.opts.onState('loading');
    let loaded = false;
    try {
      const page = await this.opts.load(to, limit, loading.signal);
      if (loading.signal.aborted) return;
      this.opts.prepend(page);
      this.next = page.nextTo;
      this.complete = page.complete || page.nextTo === undefined;
      loaded = true;
    } catch {
      // A failed page is asked for again when the view changes after a pause.
      if (!loading.signal.aborted) this.retryAt = Date.now() + retryPause;
    } finally {
      if (this.loading === loading) {
        this.loading = undefined;
        this.opts.onState('idle');
      }
    }
    if (loaded) this.check();
  }
}
