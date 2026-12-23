// SPDX-License-Identifier: AGPL-3.0-only

import { useStore } from 'zustand';
import { createStore } from 'zustand/vanilla';
import { type SummaryItem, sharedConnection } from '../../realtime/candles';

interface Summaries {
  rows: Record<string, SummaryItem>;
  socket: 'connected' | 'reconnecting' | 'unreachable';
}

/** The summaries of the instruments shown, updated at most once per animation frame. */
export const summaries = createStore<Summaries>(() => ({ rows: {}, socket: 'connected' }));

let pending: SummaryItem[] = [];

function receive(items: SummaryItem[]) {
  if (pending.push(...items) > items.length) return;
  requestAnimationFrame(() => {
    const rows = { ...summaries.getState().rows };
    for (const item of pending) rows[item.instrument] = item;
    pending = [];
    summaries.setState({ rows });
  });
}

/** The summary of an instrument, re-rendering only when it changes. */
export function useSummary(key: string): SummaryItem | undefined {
  return useStore(summaries, (s) => s.rows[key]);
}

export function useSocket(): Summaries['socket'] {
  return useStore(summaries, (s) => s.socket);
}

const settleMs = 250;

/**
 * Keeps one summary subscription for the instruments whose rows are on screen. When
 * they change, it subscribes the new set before unsubscribing the old one, so the
 * series both hold keep streaming.
 */
export class VisibleSummaries {
  private readonly shown = new Map<Element, string>();
  private readonly visible = new Set<Element>();
  private readonly observer: IntersectionObserver;
  private keys = '';
  private stop: (() => void) | undefined;
  private timer?: ReturnType<typeof setTimeout>;

  constructor(root: Element | null) {
    this.observer = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          if (e.isIntersecting) this.visible.add(e.target);
          else this.visible.delete(e.target);
        }
        this.schedule();
      },
      { root },
    );
  }

  /** Watches a row's element; returns the function that stops watching it. */
  watch(el: Element, key: string): () => void {
    this.shown.set(el, key);
    this.observer.observe(el);
    return () => {
      this.shown.delete(el);
      this.visible.delete(el);
      this.observer.unobserve(el);
      this.schedule();
    };
  }

  dispose(): void {
    clearTimeout(this.timer);
    this.observer.disconnect();
    this.stop?.();
    this.stop = undefined;
  }

  private schedule(): void {
    clearTimeout(this.timer);
    this.timer = setTimeout(() => this.resubscribe(), settleMs);
  }

  private resubscribe(): void {
    const keys = [...new Set([...this.visible].flatMap((el) => this.shown.get(el) ?? []))].sort();
    if (keys.join(' ') === this.keys) return;
    this.keys = keys.join(' ');
    const old = this.stop;
    this.stop =
      keys.length === 0
        ? undefined
        : sharedConnection().summarise({
            instruments: keys,
            onSummary: receive,
            onStatus: (socket) => summaries.setState({ socket }),
          });
    old?.();
  }
}
