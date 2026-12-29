// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { SecurityScreen } from '../../../features/auth';

export const Route = createFileRoute('/settings/security')({ component: SecurityScreen });
