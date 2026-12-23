// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute, Link } from '@tanstack/react-router';
import { useEffect, useState, useSyncExternalStore } from 'react';
import { useGetLayout } from '../../../api/generated/wickframe';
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
  const pane = doc.panes[0];
  // The chart's changes are saved once it has loaded or the user changed it, so a link
  // to a chart that cannot be shown does not replace the layout's.
  const [ready, setReady] = useState(false);
  useEffect(
    () =>
      store.onMoved((d) => {
        if (d.panes[0]) void navigate({ search: searchFromPane(d.panes[0]), replace: true });
      }),
    [store, navigate],
  );
  useEffect(() => {
    if (!search.symbol && pane) void navigate({ search: searchFromPane(pane), replace: true });
  }, [search.symbol, pane, navigate]);
  useEffect(() => {
    if (ready && search.symbol)
      store.edit({ panes: [paneFromSearch(search as ChartSearch, store.get().doc.panes[0])] });
  }, [ready, search, store]);
  if (!search.symbol || !pane) return null;
  const shown = search as ChartSearch;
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
      onView={(range) => {
        const { range: _, ...rest } = store.get().doc.panes[0] ?? pane;
        store.edit({ panes: [{ ...rest, ...(range && { range }) }] });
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
