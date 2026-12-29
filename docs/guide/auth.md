# Signing in

Server mode always needs a sign-in. Personal mode has no accounts, so none of
this applies to it. Every user has a password, unless single sign-on made their
account. On top of the password, there are three ways to sign in (FR-USER-03,
FR-USER-04):

* **Single sign-on** with an OpenID Connect issuer, such as Keycloak,
  Authentik, Google or Microsoft Entra ID.
* **Passkeys**, with the device's own unlock (WebAuthn).
* **An authenticator app**, which asks for a code after the password (TOTP,
  RFC 6238), with recovery codes in case the app is lost.

Each user manages their own under **Security**, in the header.

## Single sign-on

Register Wickframe at the issuer as a confidential web client, with the
authorization code flow. Its callback URL is your public URL followed by
`/api/v1/session/oidc/callback`, such as
`https://charts.example.com/api/v1/session/oidc/callback`. Then set:

```yaml
server:
  publicURL: https://charts.example.com
auth:
  oidc:
    issuer: https://sso.example.com/realms/main   # exactly as the issuer's ID tokens name it
    clientID: wickframe
    clientSecret: …                               # or WICKFRAME_AUTH_OIDC_CLIENT_SECRET_FILE
    name: Company SSO                             # what the sign-in button says
```

The sign-in page then offers **Sign in with Company SSO**.

* **Callback URLs** are an exact-match allow-list. By default it holds only the
  callback at `server.publicURL`. If the server is reached at more than one
  address, list each callback in `auth.oidc.redirectURLs`, and register each
  at the issuer. A sign-in uses the callback at the host the browser used, and
  is refused at any other host.
* **Who an identity is.** Wickframe knows an identity by its issuer and its
  `sub` claim, never by its email. An email the issuer sends is shown, but
  never used to find or link an account. Otherwise anyone who could get the
  issuer to say your email could sign in as you.
* **Linking an identity to an account.** A signed-in user links their own
  identity under **Security → Link your account**. It sends them to the issuer
  and back. An admin can link a user to the issuer's `sub` of the person:

  ```bash
  curl -X POST https://charts.example.com/api/v1/users/<user id>/oidc-identities \
    -H "Authorization: Bearer $ADMIN_TOKEN" -d '{"subject":"<sub>"}'
  ```

  An identity is linked to one account at most.
* **Making accounts on first sign-in** is off by default: an identity linked to
  no account is refused. Set `auth.oidc.createUsers: true` to make a member for
  it instead. With `auth.oidc.allowedDomains`, members are made only for
  verified emails (`email_verified` true) at those domains. A new account takes
  its username from `preferred_username`, or else from the email before the
  `@`, with `-2`, `-3` and so on added if the name is taken. It has no password.
* Single sign-on does not ask for a TOTP code. The issuer's own second factor
  protects it, so turn one on at the issuer.

How a sign-in is checked:

* It uses the authorization code flow with PKCE (S256).
* The state, the nonce and the PKCE verifier live in the browser's server-side
  session, which a callback can use only once, within 10 minutes.
* The ID token's signature is checked against the issuer's published keys
  (JWKS). Its issuer, its audience (and its `azp` when it names several) and
  its nonce must be this sign-in's. Its expiry and issue time are checked with
  1 minute of clock skew allowed.

The issuer is found through its discovery document the first time someone
signs in, so the server starts even when the issuer is down.

## Passkeys

Passkeys are on in server mode when `server.publicURL` names a domain: they use
its host as the relying party ID and its origin. A passkey cannot be bound to an
IP address. Set `auth.passkeys.rpID` and `auth.passkeys.origins` for anything
else, such as a parent domain shared by several hosts.

* A signed-in user adds passkeys under **Security**, each with a name. They can
  rename one, or remove it, which stops it signing in at once.
* The sign-in page offers **Sign in with a passkey**. Wickframe asks the
  device to verify the user, with a PIN, fingerprint or face, so a passkey needs
  no TOTP code.
* A passkey whose signature counter goes back, as a cloned authenticator's
  does, is refused and the attempt is logged. Synced passkeys, which always
  report 0, are not affected.

## Authenticator app and recovery codes

Under **Security → Set up an authenticator app**, add the key it shows to any
authenticator app (30 s codes, 6 digits, SHA-1), then enter a code to turn it
on. From then on, signing in with a password also asks for a code.

* A code is accepted one 30 s step either side of the server's time. Each step
  works once, so a code someone sees you type cannot be reused.
* Code attempts are limited to 5 every 5 minutes per user, from any address,
  on top of the 10 sign-in attempts a minute per address.
* Turning the app on shows **10 recovery codes**, once. Each signs in once in
  place of a code. **New recovery codes** replaces them all. Wickframe keeps
  only their SHA-256 hashes, and keeps the app's key encrypted with the secret
  key (`security.secretKey`).

## Confirming it is you

Adding or removing a passkey, turning the app on or off, getting new recovery
codes, and linking or unlinking an identity all need a sign-in in the last
5 minutes. After that, **Security** asks for your password or a code first.
Signing in again works too.

## What is recorded

Each sign-in, successful or not, and each of the changes above is written to
the audit log (FR-USER-07) and to the app's system events, with the method,
the client address and the outcome. No password, code, key or token is ever
recorded. Signing in, and confirming it is you, start a new session ID.

## The browser redirects

`GET /api/v1/session/oidc/start` (with `?link=true` to link) and
`GET /api/v1/session/oidc/callback` are browser navigations, so they are left
out of the OpenAPI document. A failed sign-in sends the browser to
`/?signInError=<why>`, and a failed link to `/settings/security?error=<why>`.
