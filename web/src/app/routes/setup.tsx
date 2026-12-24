// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute, redirect } from '@tanstack/react-router';

// The server logs this URL for first-run setup, which the gate shows wherever
// it is needed; once it is done, the address leads to the chart.
export const Route = createFileRoute('/setup')({
  beforeLoad: () => {
    throw redirect({ to: '/' });
  },
});
