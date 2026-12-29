// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { type FormEvent, type ReactNode, useState } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  passkeyRequestOptions,
  setUp,
  signIn,
  signInWithPasskey,
  useGetSession,
} from '../../api/generated/wickframe';
import { field, problemText } from './problem';
import { getPasskey, passkeysSupported } from './webauthn';

/**
 * Renders its children once someone may use the app: always in personal mode,
 * and in server mode once a user is signed in. Until then it shows first-run
 * setup or sign-in.
 */
export function Gate({ children }: { children: ReactNode }) {
  const session = useGetSession();
  if (session.isPending) return null;
  if (session.isError) {
    return (
      <p role="alert" className="p-4">
        {problemText(session.error)}
      </p>
    );
  }
  const { mode, setupRequired, user, signIn: methods } = session.data;
  if (mode === 'personal' || user) return children;
  return setupRequired ? (
    <Setup />
  ) : (
    <SignIn oidc={methods?.oidc} passkeys={methods?.passkeys ?? false} />
  );
}

function useSubmit(send: () => Promise<unknown>) {
  const qc = useQueryClient();
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setNotice('');
    setBusy(true);
    try {
      await send();
      // Everything cached belonged to nobody, or to the user before.
      await qc.resetQueries();
    } catch (err) {
      setNotice(problemText(err));
    } finally {
      setBusy(false);
    }
  };
  return { submit, notice, busy };
}

/** A single sign-on that failed comes back with why, in signInError. */
const signInError = () => new URLSearchParams(window.location.search).get('signInError') ?? '';

function SignIn({ oidc, passkeys }: { oidc?: string | undefined; passkeys: boolean }) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  // Asked for once the password is right and the user has an authenticator app.
  const [needCode, setNeedCode] = useState(false);
  const { submit, notice, busy } = useSubmit(async () => {
    try {
      await signIn({ username, password, ...(needCode && { code }) });
    } catch (err) {
      if (
        !needCode &&
        err instanceof ProblemError &&
        err.problem.errors?.[0]?.location === 'body.code'
      ) {
        setNeedCode(true);
        throw new Error('Enter a code from your authenticator app, or a recovery code.');
      }
      throw err;
    }
  });
  const passkey = useSubmit(async () => {
    const credential = await getPasskey(await passkeyRequestOptions());
    if (credential) await signInWithPasskey({ credential });
  });
  const shown = notice || passkey.notice || signInError();
  return (
    <form onSubmit={submit} className="mx-auto mt-16 flex max-w-xs flex-col gap-3">
      <h1 className="text-lg font-medium">Sign in to Wickframe</h1>
      {shown && (
        <p role="alert" className="text-sm font-medium">
          {shown}
        </p>
      )}
      {oidc && (
        <a
          href="/api/v1/session/oidc/start"
          className="rounded border border-border px-2 py-1 text-center"
        >
          Sign in with {oidc}
        </a>
      )}
      {passkeys && passkeysSupported() && (
        <button
          type="button"
          disabled={passkey.busy}
          onClick={passkey.submit}
          className="rounded border border-border px-2 py-1"
        >
          Sign in with a passkey
        </button>
      )}
      <label className="flex flex-col text-sm">
        Username
        <input
          className={field}
          autoComplete="username"
          required
          value={username}
          onChange={(e) => setUsername(e.target.value)}
        />
      </label>
      <label className="flex flex-col text-sm">
        Password
        <input
          className={field}
          type="password"
          autoComplete="current-password"
          required
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
      </label>
      {needCode && (
        <label className="flex flex-col text-sm">
          Code
          <input
            className={`${field} font-mono`}
            autoComplete="one-time-code"
            required
            value={code}
            onChange={(e) => setCode(e.target.value)}
          />
        </label>
      )}
      <button type="submit" disabled={busy} className="rounded border border-border px-2 py-1">
        Sign in
      </button>
    </form>
  );
}

function Setup() {
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const { submit, notice, busy } = useSubmit(() => setUp({ token, username, password }));
  return (
    <form onSubmit={submit} className="mx-auto mt-16 flex max-w-sm flex-col gap-3">
      <h1 className="text-lg font-medium">Set up Wickframe</h1>
      <p className="text-sm text-muted-foreground">
        Make the first admin. The server logged a setup token when it started; the admin keeps
        everything made in personal mode on this database.
      </p>
      {notice && (
        <p role="alert" className="text-sm font-medium">
          {notice}
        </p>
      )}
      <label className="flex flex-col text-sm">
        Setup token
        <input
          className={`${field} font-mono`}
          autoComplete="off"
          required
          value={token}
          onChange={(e) => setToken(e.target.value)}
        />
      </label>
      <label className="flex flex-col text-sm">
        Admin username
        <input
          className={field}
          autoComplete="username"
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
      <button type="submit" disabled={busy} className="rounded border border-border px-2 py-1">
        Make the admin
      </button>
    </form>
  );
}
