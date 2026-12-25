// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { ChannelsScreen } from '../../../features/alerts';

export const Route = createFileRoute('/settings/notifications')({ component: ChannelsScreen });
