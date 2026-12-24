// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { SourcesScreen } from '../../../features/sources';

export const Route = createFileRoute('/settings/sources')({ component: SourcesScreen });
