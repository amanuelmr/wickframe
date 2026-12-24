# ASVS 5.0 Level 2 checklist (server mode)

Each in-scope requirement of [OWASP ASVS 5.0.0](https://github.com/OWASP/ASVS/tree/v5.0.0/5.0/en)
at levels 1 and 2, with the code or test that covers it, or **open**, or n/a with
why ([security §8](../architecture/11-security.md#8-asvs-50-level-2-tracking-server-mode)).
Personal mode has no accounts and listens only on loopback, so this covers server
mode. Started with sign-in in M2; the chapters not listed yet (V1, V2, V4, V5,
V11 to V16) follow in the order §8 gives.

Paths are relative to the repository. `auth_test` is `internal/app/auth_test.go`,
the server-mode suite that runs on SQLite and PostgreSQL.

## V6 Authentication

| ID | L | Status | Where |
|---|---|---|---|
| 6.1.1 | 1 | Done | Lockout and per-address limits: `signIn` in `api/openapi.yaml`, `identity.LockAfter`. A lock never shows, so it cannot be used to find accounts. |
| 6.1.2 | 2 | **Open** | No list of context-specific words yet. |
| 6.1.3 | 2 | Done | Password sign-in, the one-time setup token, and on the host `wickframe user create` and `reset-password` ([install guide](../guide/install.md#first-start), [locked out](../guide/install.md#locked-out)). |
| 6.2.1 | 1 | Done | At least 12 characters: `identity.MinPassword`. |
| 6.2.2 | 1 | Done | `PUT /api/v1/session/password`, Settings → Password. |
| 6.2.3 | 1 | Done | `identity.Service.ChangePassword` checks the current password. |
| 6.2.4 | 1 | **Open** | No common-password list yet. |
| 6.2.5 | 1 | Done | Only a length rule. |
| 6.2.6 | 1 | Done | `type="password"` fields in `web/src/features/auth`. |
| 6.2.7 | 1 | Done | No paste blocking; `autocomplete` set for password managers. |
| 6.2.8 | 1 | Done | Passwords are hashed as sent, untrimmed. |
| 6.2.9 | 2 | Done | Up to 128 characters: `identity.MaxPassword`. |
| 6.2.10 | 2 | Done | No expiry. |
| 6.2.11 | 2 | **Open** | With 6.1.2. |
| 6.2.12 | 2 | **Open** | No breached-password check yet; ADR-0014 asks for an offline list. |
| 6.3.1 | 1 | Done | `auth_test`: "failed sign-ins lock the account and are limited per address"; `identity` `TestFailedSignInsLockTheAccountWithBackoff`. |
| 6.3.2 | 1 | Done | No default account or password: the first admin comes from the setup token. |
| 6.3.3 | 2 | **Open** | Passkeys and TOTP are M3 (ADR-0014). |
| 6.3.4 | 2 | Done | Every operation declares its access: `httpapi` `TestEveryOperationDeclaresWhoMayCallIt`, `TestAnOperationThatDeclaresNoAccessIsRefused`. |
| 6.4.1 | 1 | Done | The setup token is 192 random bits, works once, and ends at restart: `identity` `TestSetupNeedsItsTokenAndMakesThePersonalOwnerTheFirstAdmin`. |
| 6.4.2 | 1 | Done | No hints or secret questions. |
| 6.4.3 | 2 | n/a | No password reset, and no MFA yet. |
| 6.4.4 | 2 | n/a | No MFA yet. |
| 6.5.1–6.5.5 | 2 | n/a | No MFA yet (M3). |
| 6.6.1–6.6.3 | 2 | n/a | No out-of-band authentication. |
| 6.8.1–6.8.4 | 2 | n/a | No identity provider yet (OIDC is M3). |

## V7 Session management

| ID | L | Status | Where |
|---|---|---|---|
| 7.1.1 | 2 | Done | `auth.session.idleTimeout` (7 days) and `auth.session.lifetime` (30 days), ADR-0014's, in the [configuration reference](../guide/configuration.md). |
| 7.1.2 | 2 | **Open** | Sessions per account are not limited, and this is not documented as a decision yet. |
| 7.1.3 | 2 | n/a | No federation. |
| 7.2.1 | 1 | Done | Sessions are checked on the server: `httpapi` `Services.principal`. |
| 7.2.2 | 1 | Done | Reference tokens from scs v2. |
| 7.2.3 | 1 | Done | scs makes 256-bit tokens with `crypto/rand`. |
| 7.2.4 | 1 | Done | `auth_test`: "signing in starts a new session, so a planted one is worthless". |
| 7.3.1 | 2 | Done | scs `IdleTimeout`: `internal/app/sessions.go`. |
| 7.3.2 | 2 | Done | scs `Lifetime`: `internal/app/sessions.go`. |
| 7.4.1 | 1 | Done | `auth_test`: "signing out, a new password and a new role end sessions at once". |
| 7.4.2 | 1 | n/a | Accounts cannot be disabled or deleted yet; when they can, raising the epoch ends their sessions. |
| 7.4.3 | 2 | Done | A new password ends every other session, without asking: same test. |
| 7.4.4 | 2 | Done | Sign out is in the header of every signed-in page. |
| 7.4.5 | 2 | **Open** | An admin ends a user's sessions only by changing their role; no control to end them, or everyone's, yet. |
| 7.5.1 | 2 | Done | A new password needs the current one; there are no other sensitive attributes yet. |
| 7.5.2 | 2 | **Open** | No list of one's sessions yet. |
| 7.6.1–7.6.2 | 2 | n/a | No federation. |

## V8 Authorization

| ID | L | Status | Where |
|---|---|---|---|
| 8.1.1 | 1 | Done | Roles and scopes: [API §6](../architecture/09-api.md#6-authentication-and-authorisation); each operation's access in `internal/api/httpapi`. |
| 8.1.2 | 2 | n/a | No field is readable or writable by some users of a resource and not others. |
| 8.2.1 | 1 | Done | Deny by default (see 6.3.4); admin-only operations: `auth_test`, "one user cannot reach another's layouts, drawings or watchlists", last part. |
| 8.2.2 | 1 | Done | Owner checks in `internal/workspace`; same `auth_test` case, for every resource type: 404 for another's. |
| 8.2.3 | 2 | Done | Request bodies reject unknown fields, and none sets an owner or role except an admin's `updateUser`. |
| 8.3.1 | 1 | Done | Ownership in the service layer, roles in the API middleware, both on the server. |
| 8.4.1 | 2 | n/a | One tenant per installation. |

## V3 Web frontend security: cookies and origin separation

| ID | L | Status | Where |
|---|---|---|---|
| 3.3.1 | 1 | Done | `__Host-wf_session`, `Secure`: `auth_test`, "setup needs the logged token once and sets a __Host- cookie". |
| 3.3.2 | 2 | Done | `SameSite=Lax`: same test. |
| 3.3.3 | 2 | Done | `__Host-` prefix: same test. |
| 3.3.4 | 2 | Done | `HttpOnly`, set only by `Set-Cookie`: same test. |
| 3.5.1 | 1 | Done | `http.CrossOriginProtection` on every unsafe method: `auth_test`, "a page from another origin cannot change anything". |
| 3.5.2 | 1 | n/a | No CORS. |
| 3.5.3 | 1 | Done | Changes need POST, PUT, PATCH or DELETE; GET changes nothing. |
| 3.5.4 | 2 | n/a | One application per host. |
| 3.5.5 | 2 | n/a | No `postMessage`. |
