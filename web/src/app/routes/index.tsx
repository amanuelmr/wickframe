// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute, Navigate } from '@tanstack/react-router';
import { useListLayouts } from '../../api/generated/wickframe';
import { type ChartSearch, parseChartSearch } from '../../features/chart/search';

export const Route = createFileRoute('/')({
  validateSearch: (s): Partial<ChartSearch> =>
    typeof s.symbol === 'string' ? parseChartSearch(s) : {},
  // Opens the default layout, showing the chart a link names in it.
  component: function Start() {
    const search = Route.useSearch();
    const { data, error } = useListLayouts({ pageSize: 500 });
    const to = data?.items.find((l) => l.default) ?? data?.items[0];
    if (error) return <p role="alert">The layouts could not be loaded.</p>;
    return to ? (
      <Navigate to="/chart/$layoutId" params={{ layoutId: to.id }} search={search} replace />
    ) : null;
  },
});
