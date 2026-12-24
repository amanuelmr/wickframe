// SPDX-License-Identifier: AGPL-3.0-only

import { createRootRoute, Outlet } from '@tanstack/react-router';
import { Gate } from '../../features/auth';
import { Shell } from '../Shell';

export const Route = createRootRoute({
  component: () => (
    <Gate>
      <Shell>
        <Outlet />
      </Shell>
    </Gate>
  ),
});
