# 11 · Security Architecture and Threat Model

| | |
|---|---|
| **Status** | Accepted (living document — update when a trust boundary changes) |
| **Last reviewed** | 2026-11-13 |
| **Requirements** | NFR-SEC-01…06, FR-USER-*, FR-ALERT-07 |
| **Decisions** | [ADR-0014](../adr/0014-authentication.md), [ADR-0015](../adr/0015-supply-chain-and-release.md), [ADR-0011](../adr/0011-scripting-engine.md), [ADR-0016](../adr/0016-connector-extension-model.md) |

## 1. Assets

| Asset | Why it matters | Sensitivity |
|---|---|---|
| Data-source credentials (broker or vendor API keys) | Some keys may have **trading or withdrawal permissions** if users misconfigure them. | Critical |
| Notification secrets (bot tokens, SMTP passwords, webhook secrets) | Impersonation, spam, pivoting into user systems | High |
| User accounts and sessions, API tokens | Account takeover | High |
| Watchlists, alerts, layouts | Reveal trading intent and positions | Medium–High (privacy) |
| Integrity of alerts and webhooks | A forged webhook could trigger a user's trading bot | High |
| Release artifacts | A supply-chain compromise affects all users | Critical |
| Market data | Licensed content; must not be redistributed (ADR-0006) | Medium (legal) |

## 2. Trust boundaries

```mermaid
flowchart LR
    subgraph internet["Untrusted"]
        browser["Browser / API client"]
        src["Market data sources"]
        recv["Webhook receivers & notifiers"]
        plug["Third-party plugins (M4)"]
    end
    subgraph wf["Wickframe process (trusted)"]
        api["HTTP/WS API"]
        core["Domain modules"]
        script["Script sandbox (M4)"]
    end
    db[("Database (trusted storage)")]
    browser -- "TB1: authN, authZ, input validation" --> api
    api --> core
    core -- "TB2: parse & validate untrusted feeds" --- src
    core -- "TB3: SSRF-guarded outbound" --> recv
    core -- "TB4: sandbox limits" --> script
    core -- "TB5: process isolation, gRPC" --> plug
    core -- "TB6: parameterised SQL, encrypted secrets" --> db
```

## 3. STRIDE threat analysis (key threats and controls)

| ID | Threat | Category | Boundary | Controls |
|---|---|---|---|---|
| T1 | Personal-mode server exposed on the LAN or internet with no auth | Elevation of privilege | TB1 | Personal mode has no accounts, so it refuses a non-loopback bind (FR-USER-01); to listen elsewhere, run in server mode, which always requires sign-in (FR-USER-02). The container image runs in server mode, as a published port reaches the container only off its loopback. The desktop app admits only its window: a single-use 256-bit handoff code, valid 30 s, in the path its window opens at, sets a per-launch secret cookie that every other request needs, and its origin is the only Host answered ([desktop guide](../guide/desktop.md#how-it-is-protected)); startup warning banner. |
| T2 | Credential stuffing / brute force | Spoofing | TB1 | Argon2id; per-account and per-IP rate limits with backoff; optional TOTP and passkeys; audit log; generic error messages. |
| T3 | Session hijacking or fixation | Spoofing | TB1 | `__Host-` HttpOnly Secure SameSite cookie; rotation on login; idle and absolute timeouts; logout invalidates server-side. |
| T4 | CSRF, cross-site WebSocket hijacking and DNS rebinding | Tampering | TB1 | `http.CrossOriginProtection`; `Origin` check on WS upgrade; `Host` check on every request (`421` for a name that is not the server's); SameSite cookies. |
| T5 | IDOR: reading or editing another user's layouts or alerts, or doing more with a shared one than its share allows | Information disclosure / tampering | TB1 | Owner and share checks in the service layer, in one query that returns the owner and the caller's access; `404` for invisible resources and `403` for a shared one beyond its access; the authorization matrix (§4.1) runs every operation for every principal and resource on every PR. |
| T6 | XSS via user-controlled names or messages | Tampering | TB1 | React text rendering; no `dangerouslySetInnerHTML`; strict CSP without `unsafe-inline`; per-channel escaping in notifications. |
| T7 | Injection (SQL) | Tampering | TB6 | sqlc-generated parameterised queries only; no string-built SQL (lint rule). |
| T8 | Malicious or malformed market-data feed (huge messages, NaN, decompression bombs) | Denial of service / tampering | TB2 | Message size limits; streaming JSON decoding with limits; candle validation invariants; per-source panic isolation. |
| T9 | SSRF via webhook or ntfy URLs to internal services or cloud metadata | Information disclosure | TB3 | Post-resolution IP block-list in a custom dialer (defeats DNS rebinding); https-only default; redirect limits ([alerts §7](07-alerts.md#7-outbound-request-safety-ssrf)). The OIDC issuer is not on this path: only the operator sets it, and it is often on a private network, so it is reached directly, over https unless it is on loopback. |
| T10 | Forged or replayed webhooks to a user's bot | Spoofing | TB3 | Standard Webhooks HMAC signatures with timestamps and IDs; documented verification. |
| T11 | Secrets leaked via API responses, logs or backups | Information disclosure | all | Write-only secret fields; encryption at rest (§5); log redaction (§7); backups contain ciphertext only. |
| T12 | Malicious user script (M4) escaping or exhausting resources | Elevation / DoS | TB4 | No ambient capabilities; step, time and memory limits; separate worker pool; scripts run in a worker process with OS memory limits in every mode (ADR-0011, ADR-0018). |
| T13 | Malicious third-party plugin (M4) | Elevation | TB5 | Explicit operator enablement with a pinned checksum; separate process; least-privilege gRPC surface (plugins never receive DB access or other sources' secrets). |
| T14 | Compromised dependency or build pipeline | Tampering | supply chain | Pinned actions, SBOMs, govulncheck, cosign signatures, provenance, Scorecard (ADR-0015). |
| T15 | Template injection in notification messages | Tampering | TB3 | `text/template` with whitelisted functions, time and size caps; data escaped per channel. |
| T16 | Resource exhaustion via many WS subscriptions or heavy history requests | DoS | TB1 | Subscription caps, per-principal rate limits, request size and range limits, the source limiter. |
| T17 | Repudiation of security-relevant actions | Repudiation | TB1 | Append-only audit log (FR-USER-07) with actor, IP, user agent and outcome; sign-ins and changes to how a user signs in are also recorded as auth events in `system_events`, delivered to no channel. |
| T18 | OIDC login CSRF, code injection or ID token substitution: an attacker's sign-in completed in the victim's browser, or a stolen code or token replayed | Spoofing | TB1, TB3 | Authorization code flow with PKCE S256; state, nonce and verifier kept in the server-side session, single-use and expiring after 10 min; ID token signature checked against the issuer's JWKS, with `iss`, `aud` (and `azp` for several audiences), `exp` and `iat` checked with 1 min skew, and the nonce compared in constant time; callback URL from an exact-match allow-list ([auth guide](../guide/auth.md#single-sign-on)). |
| T19 | Account takeover by linking: an issuer identity whose email matches an existing account signs in as it | Spoofing / elevation | TB1 | Identities keyed by issuer and `sub`, never by email; linking only from a signed-in session with a recent sign-in, or by an admin; one account per identity (unique index); accounts made on first sign-in only if the operator enables it, then only for verified emails at the allowed domains. |
| T20 | Cloned or phished passkey | Spoofing | TB1 | WebAuthn with the RP ID and origins from configuration, so another origin's assertion fails; user verification required; a signature counter that does not go up is refused, with a compare-and-swap on the stored count so two sign-ins cannot both use one; passkeys named and revocable. |
| T21 | TOTP brute force or replay of an observed code | Spoofing | TB1 | ±1 step only; each step accepted once (atomic `last_step` update); 5 code attempts per user per 5 min from any address, plus the per-address sign-in limit; the secret sealed with the secret key (§5). |
| T22 | Stolen recovery codes, or a stolen session changing how its user signs in | Spoofing / elevation | TB1 | Recovery codes are 80-bit random, stored as SHA-256 hashes and used once; adding or removing passkeys, turning TOTP on or off, new recovery codes and linking or unlinking identities need a sign-in or confirmation in the last 5 min; the session ID changes on every sign-in, confirmation and TOTP change. |

## 4. Authentication and authorisation

Specified in [ADR-0014](../adr/0014-authentication.md) and the
[API conventions §6](09-api.md#6-authentication-and-authorisation). Summary:
server-side sessions, Argon2id passwords, scoped opaque API tokens (hashed),
optional OIDC, passkeys and TOTP, roles plus ownership checks in services, deny by
default. The [auth guide](../guide/auth.md) covers single sign-on, passkeys, TOTP
and recovery codes, and threats T18–T22 above their controls. A password
sign-in asks for a TOTP code once the user has turned it on. A single sign-on
does not, as the issuer's own second factor protects it. A passkey does not
either, as it verifies its user.

### 4.1 Roles, sharing and the authorization matrix

Server mode has two roles (FR-USER-05): **admin**, who also manages users,
sources, candle imports and the audit log, and **member**. A user's layouts,
watchlists, alerts, channels and tokens are private, from admins too. An owner
shares a layout, with its drawings, or a watchlist with another user,
read-only or to edit:

| | Owner | Edit share | Read share | Anyone else, admins included |
|---|---|---|---|---|
| Read it, and follow it on the `layout` WebSocket channel | yes | yes | yes | `404` |
| Change it, with the same `If-Match` versions as the owner | yes | yes | `403` | `404` |
| Make it their default layout | yes | `403` | `403` | `404` |
| Share it, list or revoke its shares, or delete it | yes | `403` | `403` | `404` |

Alerts, channels and tokens are never shared, and an alert follows only drawings
of its owner's own layouts. A revoke takes effect at once for REST, and for an
open `layout` subscription, which the server checks again on each change and
ends with `not_found`. Each share and revoke is audited, as are role changes.
Personal mode has no other users and refuses to share.

`internal/app/authz_matrix_test.go` holds the matrix: for each operation the API
registers, hidden ones included, the answer to an anonymous caller, a member and
an admin, on their own resource, one shared with them read-only or to edit, and
someone else's. The test enumerates the operations from the API itself, so an
operation added without a row fails it, as does any answer that differs. A
companion test covers who may subscribe to each WebSocket channel. In short:

* Anonymous callers get `401` everywhere but the sign-in, setup and session
  operations.
* Members get `403` on the admin operations: users, sources, candle and
  corporate-action imports, and the audit log.
* Everyone, admins included, gets `404` for another user's private resource.
* A WebSocket lasts only while the session or API token it opened with still
  signs it in. Signing out, a new password, role or sign-in factor, or a
  revoked token closes it at once with `1008`, and the server checks again
  before each `layout` message and every minute, for sessions that expired or
  were ended from the command line. No channel is admin-only.

## 5. Secrets at rest

* **Algorithm:** XChaCha20-Poly1305 (`golang.org/x/crypto/chacha20poly1305`).
  Its 192-bit random nonces are safe to generate randomly at any volume.
* **Key hierarchy:** a 256-bit **master key** supplied by:
  1. `security.secretKey` (base64, `WICKFRAME_SECURITY_SECRET_KEY`) or
     `security.secretKeyFile` (`WICKFRAME_SECURITY_SECRET_KEY_FILE`). This is required
     in server mode; startup fails if it is missing.
  2. In personal mode, if neither is set: auto-generated on first run into
     `<data dir>/secret.key` with permissions `0600` (on Windows, an owner-only
     ACL). The user is told to back it up.
* **Format:** `v1:<keyID>:<nonce>:<ciphertext>`, where `keyID` is the first 8 hex
  characters of the SHA-256 of the key. The *associated data* binds each
  ciphertext to its table, column and row ID, encoded with length-prefixed fields
  so values cannot shift between fields, and ciphertexts cannot be swapped between rows.
* **Rotation:** `wickframe secrets rotate --new-key-file …` re-encrypts all secrets
  under a new key ID, in a resumable job. The old key stays readable until rotation
  completes.
* TOTP secrets are sealed the same way (`totp_credentials.secret`). Recovery codes
  and API tokens are random enough to keep only as SHA-256 hashes.
* Secrets are **write-only** through the API. Responses show only
  `"configured": true` and, for API keys, the last 4 characters.

## 6. Transport and HTTP hardening

* TLS is terminated at a reverse proxy, such as Caddy, Traefik or an Ingress;
  the server itself speaks plain HTTP and has no TLS settings. Use TLS 1.2 at
  least, 1.3 preferred.
* `server.trustedProxies` controls whether `X-Forwarded-*` headers are honoured
  (default: none), so clients can't spoof their IP.
* Security headers on every response: `Content-Security-Policy` (see
  [frontend §8](10-frontend.md#8-security-client-side)), `X-Content-Type-Options: nosniff`,
  `X-Frame-Options: DENY` (for browsers without `frame-ancestors`),
  `Referrer-Policy: strict-origin-when-cross-origin`,
  `Cross-Origin-Opener-Policy: same-origin`, and `Permissions-Policy` denying
  the camera, microphone, location, payment and device APIs. The reverse proxy
  that terminates TLS sets `Strict-Transport-Security`.
* Server timeouts: `ReadHeaderTimeout` 10 s, `ReadTimeout` 30 s, `WriteTimeout` 60 s
  (not applied to WebSocket connections, which use per-message deadlines),
  `IdleTimeout` 120 s; `MaxHeaderBytes` 64 KiB; request body limits per route
  (default 1 MiB; imports up to 100 MiB, streamed).

## 7. Logging and privacy

* A redaction layer in the slog handler masks known secret-bearing attributes
  (`password`, `token`, `secret`, `apiKey`, `authorization`, `cookie`) and URL
  query strings on outbound requests.
* No market positions or watchlist contents in logs at `info` level.
* No telemetry by default (FR-OPS-06). The only outbound connections are those the
  user configured.
* Personal data is minimal: username, optional display name and email (for email
  notifications). Data export and account deletion are supported.

## 8. ASVS 5.0 Level 2 tracking (server mode)

A [checklist](../security/asvs-l2.md), started in M2, maps each in-scope ASVS
requirement to its implementation and test, with chapters prioritised in this
order: authentication, session management, access control, validation and
encoding, cryptography at rest, error handling and logging, data protection,
communication security, configuration, and API/web service. Items marked "not
applicable" carry a justification.

## 9. Security testing

| Activity | Cadence |
|---|---|
| Unit and integration tests for T1–T22 controls, and the authorization matrix (§4.1) | Every PR |
| `govulncheck`, `pnpm audit`, secret scanning | Every PR plus nightly |
| Go native fuzzing (parsers, condition compiler, WS protocol decoder) | Nightly (time-boxed), and every PR for 30 s per target |
| DAST baseline scan (for example OWASP ZAP baseline) against an E2E deployment | Nightly |
| Threat model review | Each milestone, and on new trust boundaries |
| External review / pentest | Before 1.0 if funding allows |

## 10. Vulnerability handling

See [SECURITY.md](../../SECURITY.md): private reporting through GitHub Security
Advisories, acknowledgement within 3 business days, coordinated disclosure, CVE
assignment through GitHub, and fixes released as patch versions with advisories.
