// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { signOut, useGetSession } from '../../api/generated/wickframe';

/** The signed-in user's links in the header: none in personal mode, which has no accounts. */
export function AccountLinks() {
  const qc = useQueryClient();
  const user = useGetSession().data?.user;
  if (!user) return null;
  return (
    <>
      <span className="text-sm text-muted-foreground">{user.username}</span>
      {user.role === 'admin' && (
        <>
          <Link to="/settings/users" className="text-sm underline">
            Users
          </Link>
          <Link to="/settings/audit" className="text-sm underline">
            Audit log
          </Link>
        </>
      )}
      <Link to="/settings/tokens" className="text-sm underline">
        API tokens
      </Link>
      <Link to="/settings/password" className="text-sm underline">
        Password
      </Link>
      <Link to="/settings/security" className="text-sm underline">
        Security
      </Link>
      <button
        type="button"
        className="text-sm underline"
        onClick={async () => {
          await signOut().catch(() => undefined);
          await qc.resetQueries();
        }}
      >
        Sign out
      </button>
    </>
  );
}
