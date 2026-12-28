// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute, Link } from '@tanstack/react-router';
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { type Pane, useGetLayout } from '../../../api/generated/wickframe';
import { ChartScreen } from '../../../features/chart/ChartScreen';
import { flushDrawings } from '../../../features/chart/LiveChart';
import {
  type ChartSearch,
  paneFromSearch,
  parseChartSearch,
  searchFromPane,
} from '../../../features/chart/search';
import { LayoutMenu, type LayoutStore, layoutStore } from '../../../features/layouts';

export const Route = createFileRoute('/chart/$layoutId')({
  // A link with a symbol shows that chart in the layout; without one, the layout's own.
  validateSearch: (s): Partial<ChartSearch> =>
    typeof s.symbol === 'string' ? parseChartSearch(s) : {},
  component: function ChartRoute() {
    const { layoutId } = Route.useParams();
    const { data, error } = useGetLayout(layoutId);
    if (error)
      return (
        <p role="alert">
          There is no such layout. <Link to="/">Open the default layout</Link>
        </p>
      );
    return data ? <LayoutChart key={layoutId} store={layoutStore(data)} /> : null;
  },
});

function LayoutChart({ store }: { store: LayoutStore }) {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const { layout, doc } = useSyncExternalStore(store.subscribe, store.get);
  const [active, setActive] = useState(0);
  // Read by the effect that saves the search, which runs only when the search changes.
  const at = useRef(0);
  at.current = Math.min(active, doc.panes.length - 1);
  const pane = doc.panes[at.current];
  // The chart's changes are saved once it has loaded or the user changed it, so a link
  // to a chart that cannot be shown does not replace the layout's.
  const [ready, setReady] = useState(false);
  useEffect(
    () =>
      store.onMoved((d) => {
        const p = d.panes[Math.min(at.current, d.panes.length - 1)];
        if (p) void navigate({ search: searchFromPane(p), replace: true });
      }),
    [store, navigate],
  );
  useEffect(() => {
    if (!search.symbol && pane) void navigate({ search: searchFromPane(pane), replace: true });
  }, [search.symbol, pane, navigate]);
  useEffect(() => {
    if (!ready || !search.symbol) return;
    const d = store.get().doc;
    const next = paneFromSearch(search as ChartSearch, d.panes[at.current]);
    // A synced instrument or timeframe changes in every chart of the grid.
    const panes = d.panes.map((p, i) => {
      if (i === at.current) return next;
      const shared = {
        ...p,
        ...(d.sync?.symbol && { instrument: next.instrument }),
        ...(d.sync?.interval && { tf: next.tf }),
      };
      if (shared.instrument === p.instrument && shared.tf === p.tf) return p;
      const { range: _, ...rest } = shared;
      return rest;
    });
    store.edit({ ...d, panes });
  }, [ready, search, store]);
  if (!search.symbol || !pane) return null;
  const shown = search as ChartSearch;
  const setPane = (i: number, f: (p: Pane) => Pane) => {
    const d = store.get().doc;
    store.edit({ ...d, panes: d.panes.map((p, j) => (j === i ? f(p) : p)) });
  };
  const viewed = (i: number, range: Pane['range']) =>
    setPane(i, ({ range: _, ...rest }) => ({ ...rest, ...(range && { range }) }));
  return (
    <ChartScreen
      {...shown}
      layout={layout.id}
      range={pane.instrument === shown.symbol && pane.tf === shown.tf ? pane.range : undefined}
      onChange={(next) => {
        setReady(true);
        void navigate({ search: parseChartSearch({ ...next }) });
      }}
      onLoaded={() => setReady(true)}
      onView={(range) => viewed(at.current, range)}
      grid={{
        grid: doc.grid ?? '1',
        panes: doc.panes,
        active: at.current,
        sync: doc.sync ?? {},
        onActivate: (i) => {
          const p = doc.panes[i];
          if (i === at.current || !p) return;
          setActive(i);
          void navigate({ search: searchFromPane(p), replace: true });
        },
        onGrid: (g) => {
          const d = store.get().doc;
          const n = g === '2x2' ? 4 : Number(g);
          const last = d.panes[d.panes.length - 1] as Pane;
          const panes = Array.from({ length: n }, (_, i) => d.panes[i] ?? last);
          setReady(true);
          if (at.current >= n) {
            setActive(0);
            void navigate({ search: searchFromPane(panes[0] as Pane), replace: true });
          }
          store.edit({ ...d, grid: g, panes });
        },
        onSync: (sync) => {
          const { sync: _, ...d } = store.get().doc;
          store.edit(Object.keys(sync).length > 0 ? { ...d, sync } : d);
        },
        onPaneView: viewed,
      }}
      menu={
        <LayoutMenu
          store={store}
          onOpen={(id) => void navigate({ to: '/chart/$layoutId', params: { layoutId: id } })}
          flushDrawings={() => flushDrawings(layout.id)}
        />
      }
    />
  );
}
