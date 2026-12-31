// SPDX-License-Identifier: AGPL-3.0-only

import { QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createRouter, RouterProvider } from '@tanstack/react-router';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { ProblemError } from './api/fetch';
import { getGetSessionQueryKey } from './api/generated/wickframe';
import { routeTree } from './app/routeTree.gen';
import { routeExternalLinks } from './lib/external';
import './styles.css';

routeExternalLinks();
const router = createRouter({ routeTree });
const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // A 4xx answer, such as signed out or not allowed, is the same on a retry.
      retry: (failures, err) =>
        !(err instanceof ProblemError && err.problem.status < 500) && failures < 3,
    },
  },
  queryCache: new QueryCache({
    // A session that ended, by signing out elsewhere or a password change,
    // brings the gate back.
    onError: (err) => {
      if (err instanceof ProblemError && err.problem.status === 401) {
        void queryClient.invalidateQueries({ queryKey: getGetSessionQueryKey() });
      }
    },
  }),
});

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router;
  }
}

const root = document.getElementById('root');
if (!root) throw new Error('missing #root element');

createRoot(root).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
