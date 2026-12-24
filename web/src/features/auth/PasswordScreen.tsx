// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router';
import { type FormEvent, useState } from 'react';
import { changePassword } from '../../api/generated/wickframe';
import { field, problemText } from './problem';

/** Changes the signed-in user's password, which signs them out everywhere else. */
export function PasswordScreen() {
  const [current, setCurrent] = useState('');
  const [password, setPassword] = useState('');
  const [notice, setNotice] = useState('');
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    try {
      await changePassword({ current, password });
      setCurrent('');
      setPassword('');
      setNotice('Password changed. Your other sessions are signed out.');
    } catch (err) {
      setNotice(problemText(err));
    }
  };
  return (
    <form onSubmit={submit} className="flex max-w-xs flex-col gap-3">
      <h1 className="text-lg font-medium">Change your password</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      {notice && (
        <p role="alert" className="text-sm font-medium">
          {notice}
        </p>
      )}
      <label className="flex flex-col text-sm">
        Current password
        <input
          className={field}
          type="password"
          autoComplete="current-password"
          required
          value={current}
          onChange={(e) => setCurrent(e.target.value)}
        />
      </label>
      <label className="flex flex-col text-sm">
        New password, 12 to 128 characters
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
      <button type="submit" className="self-start rounded border border-border px-2 py-1">
        Change password
      </button>
    </form>
  );
}
