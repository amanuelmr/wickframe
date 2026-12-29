// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { type FormEvent, useState } from 'react';
import {
  addPasskey,
  disableTOTP,
  enableTOTP,
  getGetSecurityQueryKey,
  passkeyCreationOptions,
  reauthenticate,
  regenerateRecoveryCodes,
  removePasskey,
  renamePasskey,
  startTOTP,
  unlinkOIDC,
  useGetSecurity,
  useGetSession,
} from '../../api/generated/wickframe';
import { field, problemText } from './problem';
import { createPasskey, passkeysSupported } from './webauthn';

const button = 'rounded border border-border px-2 py-1 text-sm';

/**
 * The signed-in user's ways of signing in: an authenticator app and its
 * recovery codes, passkeys, and single sign-on identities. Changing them needs
 * a sign-in in the last few minutes, so it first asks them to confirm it is them.
 */
export function SecurityScreen() {
  const qc = useQueryClient();
  const methods = useGetSession().data?.signIn;
  const security = useGetSecurity();
  const [notice, setNotice] = useState(
    () => new URLSearchParams(window.location.search).get('error') ?? '',
  );
  const [codes, setCodes] = useState<string[]>([]);
  const [setup, setSetup] = useState<{ secret: string; uri: string }>();
  const [code, setCode] = useState('');
  const [name, setName] = useState('');
  const refresh = () => qc.invalidateQueries({ queryKey: getGetSecurityQueryKey() });
  const act = async (f: () => Promise<unknown>) => {
    setNotice('');
    try {
      await f();
    } catch (err) {
      setNotice(problemText(err));
    }
    await refresh();
  };

  if (security.isPending) return null;
  if (security.isError) return <p role="alert">{problemText(security.error)}</p>;
  const s = security.data;
  const recent = s.recentUntil !== undefined && new Date(s.recentUntil) > new Date();

  return (
    <div className="flex max-w-md flex-col gap-4">
      <h1 className="text-lg font-medium">Sign-in and security</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      {notice && (
        <p role="alert" className="text-sm font-medium">
          {notice}
        </p>
      )}
      {!recent && <Confirm totp={s.totp} onDone={refresh} />}

      <section className="flex flex-col gap-2">
        <h2 className="font-medium">Authenticator app</h2>
        {s.totp ? (
          <>
            <p className="text-sm">
              On: sign-ins with your password ask for a code. {s.recoveryCodesLeft} recovery codes
              left.
            </p>
            <div className="flex gap-2">
              <button
                type="button"
                className={button}
                disabled={!recent}
                onClick={() => act(async () => setCodes((await regenerateRecoveryCodes()).codes))}
              >
                New recovery codes
              </button>
              <button
                type="button"
                className={button}
                disabled={!recent}
                onClick={() => act(disableTOTP)}
              >
                Turn off
              </button>
            </div>
          </>
        ) : setup ? (
          <form
            className="flex flex-col gap-2"
            onSubmit={(e: FormEvent) => {
              e.preventDefault();
              act(async () => {
                setCodes((await enableTOTP({ code })).codes);
                setSetup(undefined);
                setCode('');
              });
            }}
          >
            <p className="text-sm">
              Add this key to your authenticator app, or <a href={setup.uri}>open it in the app</a>,
              then enter the code it shows.
            </p>
            <code className="break-all font-mono text-sm">{setup.secret}</code>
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
            <button type="submit" className={`${button} self-start`}>
              Turn on
            </button>
          </form>
        ) : (
          <button
            type="button"
            className={`${button} self-start`}
            disabled={!recent}
            onClick={() => act(async () => setSetup(await startTOTP()))}
          >
            Set up an authenticator app
          </button>
        )}
        {codes.length > 0 && (
          <div className="flex flex-col gap-1">
            <p className="text-sm font-medium">
              Your recovery codes. Each signs in once in place of a code; keep them somewhere safe,
              as they are not shown again.
            </p>
            <ul className="font-mono text-sm">
              {codes.map((c) => (
                <li key={c}>{c}</li>
              ))}
            </ul>
          </div>
        )}
      </section>

      {methods?.passkeys && (
        <section className="flex flex-col gap-2">
          <h2 className="font-medium">Passkeys</h2>
          <ul className="flex flex-col gap-1 text-sm">
            {s.passkeys.map((p) => (
              <li key={p.id} className="flex items-center gap-2">
                <span className="grow">
                  {p.name}
                  <span className="text-muted-foreground">
                    {' '}
                    {p.lastUsedAt
                      ? `last used ${new Date(p.lastUsedAt).toLocaleString()}`
                      : 'never used'}
                  </span>
                </span>
                <button
                  type="button"
                  className="underline"
                  onClick={() => {
                    const to = window.prompt('Name', p.name);
                    if (to) act(() => renamePasskey(p.id, { name: to }));
                  }}
                >
                  Rename
                </button>
                <button
                  type="button"
                  className="underline"
                  disabled={!recent}
                  onClick={() => act(() => removePasskey(p.id))}
                >
                  Remove
                </button>
              </li>
            ))}
          </ul>
          {passkeysSupported() ? (
            <form
              className="flex items-end gap-2"
              onSubmit={(e: FormEvent) => {
                e.preventDefault();
                act(async () => {
                  const credential = await createPasskey(await passkeyCreationOptions());
                  if (credential) await addPasskey({ name, credential });
                  setName('');
                });
              }}
            >
              <label className="flex grow flex-col text-sm">
                Name, such as the device
                <input
                  className={field}
                  required
                  maxLength={64}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
              </label>
              <button type="submit" className={button} disabled={!recent}>
                Add a passkey
              </button>
            </form>
          ) : (
            <p className="text-sm text-muted-foreground">This browser cannot add passkeys.</p>
          )}
        </section>
      )}

      {methods?.oidc && (
        <section className="flex flex-col gap-2">
          <h2 className="font-medium">Single sign-on with {methods.oidc}</h2>
          <ul className="flex flex-col gap-1 text-sm">
            {s.identities.map((i) => (
              <li key={i.id} className="flex items-center gap-2">
                <span className="grow">{i.email || i.issuer}</span>
                <button
                  type="button"
                  className="underline"
                  disabled={!recent}
                  onClick={() => act(() => unlinkOIDC(i.id))}
                >
                  Unlink
                </button>
              </li>
            ))}
          </ul>
          {recent && (
            <a href="/api/v1/session/oidc/start?link=true" className={`${button} self-start`}>
              Link your {methods.oidc} account
            </a>
          )}
        </section>
      )}
    </div>
  );
}

/** Asks the user to confirm it is them, with their password or a code. */
function Confirm({ totp, onDone }: { totp: boolean; onDone: () => void }) {
  const [secret, setSecret] = useState('');
  const [useCode, setUseCode] = useState(false);
  const [notice, setNotice] = useState('');
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    try {
      await reauthenticate(useCode ? { code: secret } : { password: secret });
      setSecret('');
      onDone();
    } catch (err) {
      setNotice(problemText(err));
    }
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-2 rounded border border-border p-3">
      <p className="text-sm">
        To change how you sign in, confirm it is you. Signing in again does too.
      </p>
      {notice && (
        <p role="alert" className="text-sm font-medium">
          {notice}
        </p>
      )}
      <label className="flex flex-col text-sm">
        {useCode ? 'Code from your authenticator app' : 'Password'}
        <input
          className={field}
          type={useCode ? 'text' : 'password'}
          autoComplete={useCode ? 'one-time-code' : 'current-password'}
          required
          value={secret}
          onChange={(e) => setSecret(e.target.value)}
        />
      </label>
      <div className="flex gap-2">
        <button type="submit" className={button}>
          Confirm
        </button>
        {totp && (
          <button type="button" className="text-sm underline" onClick={() => setUseCode(!useCode)}>
            {useCode ? 'Use your password' : 'Use a code instead'}
          </button>
        )}
      </div>
    </form>
  );
}
