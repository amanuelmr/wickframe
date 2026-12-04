// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { ChartScreen } from '../../features/chart/ChartScreen';
import { parseChartSearch } from '../../features/chart/search';

export const Route = createFileRoute('/')({
  validateSearch: parseChartSearch,
  component: function Chart() {
    const search = Route.useSearch();
    const navigate = Route.useNavigate();
    return (
      <ChartScreen
        {...search}
        onChange={(next) => navigate({ search: parseChartSearch({ ...next }) })}
      />
    );
  },
});
