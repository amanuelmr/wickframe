// SPDX-License-Identifier: AGPL-3.0-only

import { ProblemError } from '../../api/fetch';

/** The text to show for a failed request. */
export const problemText = (err: unknown) => {
  if (err instanceof ProblemError)
    return err.problem.errors?.[0]?.message || err.problem.detail || err.problem.title;
  // fetch fails with a TypeError when the server does not answer.
  return err instanceof Error && !(err instanceof TypeError)
    ? err.message
    : 'The server could not be reached';
};

export const field = 'rounded border border-border bg-background px-2 py-1';
