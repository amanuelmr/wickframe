// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { ImportScreen } from '../../../features/imports';

export const Route = createFileRoute('/settings/import')({
  validateSearch: (s): { instrument?: string | undefined } =>
    typeof s.instrument === 'string' ? { instrument: s.instrument } : {},
  component: function ImportRoute() {
    const { instrument } = Route.useSearch();
    return <ImportScreen instrument={instrument} />;
  },
});
