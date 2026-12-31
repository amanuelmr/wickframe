// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { type FormEvent, useState } from 'react';
import {
  type CreateUserInputBodyRole,
  createUser,
  getListUsersQueryKey,
  type User,
  updateUser,
  useListUsers,
} from '../../api/generated/wickframe';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { field, problemText } from './problem';

/** Lists the users, for an admin to add them and change their roles. */
export function UsersScreen() {
  const qc = useQueryClient();
  const list = useListUsers();
  const users = list.data?.items;
  const [notice, setNotice] = useState('');
  const run = async (f: () => Promise<unknown>) => {
    setNotice('');
    try {
      await f();
      return true;
    } catch (err) {
      setNotice(problemText(err));
      return false;
    } finally {
      await qc.invalidateQueries({ queryKey: getListUsersQueryKey() });
    }
  };
  return (
    <section className="flex max-w-3xl flex-col gap-3">
      <h1 className="text-lg font-medium">Users</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      {list.isError && (
        <p role="alert" className="font-medium">
          {problemText(list.error)}
        </p>
      )}
      {notice && (
        <p role="alert" className="font-medium">
          {notice}
        </p>
      )}
      {!list.isError && (
        <>
          <ScrollRegion label="Users">
            <table className="w-full text-left text-sm">
              <thead className="border-b border-border text-muted-foreground">
                <tr>
                  <th className="py-1 font-normal">Username</th>
                  <th className="py-1 font-normal">Role</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {users?.map((u) => (
                  <Row key={u.id} user={u} run={run} />
                ))}
              </tbody>
            </table>
          </ScrollRegion>
          <AddUser run={run} />
        </>
      )}
    </section>
  );
}

function Row({ user, run }: { user: User; run: (f: () => Promise<unknown>) => Promise<boolean> }) {
  return (
    <tr>
      <td className="py-1">{user.username}</td>
      <td className="py-1">
        <select
          aria-label={`Role of ${user.username}`}
          className={field}
          value={user.role}
          onChange={(e) =>
            void run(() =>
              updateUser(
                user.id,
                { role: e.target.value as User['role'] },
                { headers: { 'If-Match': `"${user.version}"` } },
              ),
            )
          }
        >
          <option value="member">Member</option>
          <option value="admin">Admin</option>
        </select>
      </td>
    </tr>
  );
}

function AddUser({ run }: { run: (f: () => Promise<unknown>) => Promise<boolean> }) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<CreateUserInputBodyRole>('member');
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (await run(() => createUser({ username, password, role }))) {
      setUsername('');
      setPassword('');
    }
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-2 rounded border border-border p-3">
      <h2 className="font-medium">Add a user</h2>
      <label className="flex flex-col text-sm">
        Username
        <input
          className={field}
          autoComplete="off"
          required
          value={username}
          onChange={(e) => setUsername(e.target.value)}
        />
      </label>
      <label className="flex flex-col text-sm">
        Password, 12 to 128 characters
        <input
          className={field}
          type="password"
          autoComplete="new-password"
          required
          minLength={12}
          maxLength={128}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
      </label>
      <label className="flex flex-col text-sm">
        Role
        <select
          className={field}
          value={role}
          onChange={(e) => setRole(e.target.value as CreateUserInputBodyRole)}
        >
          <option value="member">Member</option>
          <option value="admin">Admin</option>
        </select>
      </label>
      <button type="submit" className="self-start rounded border border-border px-2 py-1">
        Add
      </button>
    </form>
  );
}
