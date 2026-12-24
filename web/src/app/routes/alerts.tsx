// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { AlertsScreen } from '../../features/alerts';

export const Route = createFileRoute('/alerts')({ component: AlertsScreen });
