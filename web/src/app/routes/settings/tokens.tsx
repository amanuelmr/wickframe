// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { TokensScreen } from '../../../features/auth';

export const Route = createFileRoute('/settings/tokens')({ component: TokensScreen });
