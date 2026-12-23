// SPDX-License-Identifier: AGPL-3.0-only

import { createFileRoute } from '@tanstack/react-router';
import { WatchlistManager } from '../../features/watchlists/WatchlistManager';

export const Route = createFileRoute('/watchlists')({ component: WatchlistManager });
