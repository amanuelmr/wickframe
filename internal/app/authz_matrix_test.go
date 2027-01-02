// SPDX-License-Identifier: AGPL-3.0-only

package app

// authzMatrix is what every operation answers each principal (M3 exit
// criterion, FR-USER-05), which TestEveryOperationAgainstEveryPrincipalAndResource
// checks against the running server. Each line is an operation, then its
// answer to an anonymous caller, then to a member and to an admin.
//
// For an operation on a layout (with its drawings), watchlist, alert,
// notification channel, script or API token, the four answers are for the
// caller's own, one of another user's shared with them read-only, one shared
// with them to edit, and one of another user's not shared with them. "-" is a
// share the kind cannot have: only layouts and watchlists are shared, so
// alerts, channels, scripts and tokens stay private. An operation on none of
// these has one answer per principal.
//
// "ok" is any answer that let the request through to the operation: a 2xx,
// or one about the request itself, such as 409, 412, 422, 428 or 429. 401,
// 403 and 404 are the denials: signed out, not allowed, and not visible to
// the caller. An admin sees no member's private layouts, watchlists or
// alerts. The single sign-on and passkey operations are 404 as the test
// server turns both off, and POST /session and POST /session/totp are 401 for
// the wrong credentials and code the matrix sends.
const authzMatrix = `
# method path                                                anon| member: own read edit other | admin: own read edit other
GET     /api/v1/alerts                                      401 | ok              | ok
POST    /api/v1/alerts                                      401 | ok              | ok
GET     /api/v1/alerts/{id}                                 401 | ok - - 404      | ok - - 404
PUT     /api/v1/alerts/{id}                                 401 | ok - - 404      | ok - - 404
DELETE  /api/v1/alerts/{id}                                 401 | ok - - 404      | ok - - 404
GET     /api/v1/alerts/{id}/events                          401 | ok - - 404      | ok - - 404
POST    /api/v1/alerts/{id}:pause                           401 | ok - - 404      | ok - - 404
POST    /api/v1/alerts/{id}:resume                          401 | ok - - 404      | ok - - 404
GET     /api/v1/audit                                       401 | 403             | ok
POST    /api/v1/candle-imports                              401 | 403             | ok
GET     /api/v1/candle-imports/{id}                         401 | 403             | 404
DELETE  /api/v1/candle-imports/{id}                         401 | 403             | 404
POST    /api/v1/candle-imports/{id}:start                   401 | 403             | 404
GET     /api/v1/candles                                     401 | ok              | ok
GET     /api/v1/candles:export                              401 | ok              | ok
GET     /api/v1/connectors                                  401 | ok              | ok
GET     /api/v1/drawings                                    401 | ok ok ok 404    | ok ok ok 404
POST    /api/v1/drawings:batchUpdate                        401 | ok 403 ok 404   | ok 403 ok 404
GET     /api/v1/export                                      401 | ok              | ok
POST    /api/v1/import                                      401 | ok              | ok
GET     /api/v1/indicators                                  401 | ok              | ok
GET     /api/v1/indicators/{id}/series                      401 | ok              | ok
GET     /api/v1/instruments                                 401 | ok              | ok
GET     /api/v1/instruments/{key}                           401 | ok              | ok
GET     /api/v1/instruments/{key}/corporate-actions         401 | ok              | ok
POST    /api/v1/instruments/{key}/corporate-actions:import  401 | 403             | ok
GET     /api/v1/layouts                                     401 | ok              | ok
POST    /api/v1/layouts                                     401 | ok              | ok
GET     /api/v1/layouts/{id}                                401 | ok ok ok 404    | ok ok ok 404
PATCH   /api/v1/layouts/{id}                                401 | ok 403 ok 404   | ok 403 ok 404
DELETE  /api/v1/layouts/{id}                                401 | ok 403 403 404  | ok 403 403 404
GET     /api/v1/layouts/{id}/shares                         401 | ok 403 403 404  | ok 403 403 404
POST    /api/v1/layouts/{id}/shares                         401 | ok 403 403 404  | ok 403 403 404
DELETE  /api/v1/layouts/{id}/shares/{user}                  401 | ok 403 403 404  | ok 403 403 404
GET     /api/v1/notification-channel-kinds                  401 | ok              | ok
GET     /api/v1/notification-channels                       401 | ok              | ok
POST    /api/v1/notification-channels                       401 | ok              | ok
GET     /api/v1/notification-channels/{id}                  401 | ok - - 404      | ok - - 404
PATCH   /api/v1/notification-channels/{id}                  401 | ok - - 404      | ok - - 404
DELETE  /api/v1/notification-channels/{id}                  401 | ok - - 404      | ok - - 404
POST    /api/v1/notification-channels/{id}:test             401 | ok - - 404      | ok - - 404
GET     /api/v1/notification-deliveries                     401 | ok              | ok
GET     /api/v1/notification-deliveries/{id}                401 | 404             | 404
POST    /api/v1/notification-deliveries/{id}:retry          401 | 404             | 404
GET     /api/v1/scripts                                     401 | ok              | ok
POST    /api/v1/scripts                                     401 | ok              | ok
GET     /api/v1/scripts/{id}                                401 | ok - - 404      | ok - - 404
PUT     /api/v1/scripts/{id}                                401 | ok - - 404      | ok - - 404
DELETE  /api/v1/scripts/{id}                                401 | ok - - 404      | ok - - 404
GET     /api/v1/scripts/{id}/source                         401 | ok - - 404      | ok - - 404
POST    /api/v1/scripts:validate                            401 | ok              | ok
GET     /api/v1/session                                     ok  | ok              | ok
POST    /api/v1/session                                     401 | 401             | 401
DELETE  /api/v1/session                                     401 | ok              | ok
DELETE  /api/v1/session/oidc-identities/{id}                401 | 404             | 404
GET     /api/v1/session/oidc/callback                       404 | 404             | 404
GET     /api/v1/session/oidc/start                          404 | 404             | 404
POST    /api/v1/session/passkey                             404 | 404             | 404
POST    /api/v1/session/passkey/options                     404 | 404             | 404
POST    /api/v1/session/passkeys                            401 | 404             | 404
POST    /api/v1/session/passkeys/options                    401 | 404             | 404
PATCH   /api/v1/session/passkeys/{id}                       401 | 404             | 404
DELETE  /api/v1/session/passkeys/{id}                       401 | 404             | 404
PUT     /api/v1/session/password                            401 | ok              | ok
POST    /api/v1/session/reauth                              401 | ok              | ok
POST    /api/v1/session/recovery-codes                      401 | ok              | ok
GET     /api/v1/session/security                            401 | ok              | ok
POST    /api/v1/session/totp                                401 | 401             | 401
DELETE  /api/v1/session/totp                                401 | ok              | ok
POST    /api/v1/session/totp/setup                          401 | ok              | ok
POST    /api/v1/setup                                       403 | 403             | 403
GET     /api/v1/shared                                      401 | ok              | ok
GET     /api/v1/sources                                     401 | ok              | ok
POST    /api/v1/sources                                     401 | 403             | ok
GET     /api/v1/sources/{id}                                401 | 404             | 404
PATCH   /api/v1/sources/{id}                                401 | 403             | 404
DELETE  /api/v1/sources/{id}                                401 | 403             | 404
POST    /api/v1/sources/{id}:test                           401 | 403             | 404
GET     /api/v1/tokens                                      401 | ok              | ok
POST    /api/v1/tokens                                      401 | ok              | ok
DELETE  /api/v1/tokens/{id}                                 401 | ok - - 404      | ok - - 404
GET     /api/v1/users                                       401 | 403             | ok
POST    /api/v1/users                                       401 | 403             | ok
PATCH   /api/v1/users/{id}                                  401 | 403             | ok
POST    /api/v1/users/{id}/oidc-identities                  401 | 403             | 404
GET     /api/v1/watchlists                                  401 | ok              | ok
POST    /api/v1/watchlists                                  401 | ok              | ok
GET     /api/v1/watchlists/{id}                             401 | ok ok ok 404    | ok ok ok 404
PATCH   /api/v1/watchlists/{id}                             401 | ok 403 ok 404   | ok 403 ok 404
DELETE  /api/v1/watchlists/{id}                             401 | ok 403 403 404  | ok 403 403 404
PUT     /api/v1/watchlists/{id}/items                       401 | ok 403 ok 404   | ok 403 ok 404
GET     /api/v1/watchlists/{id}/shares                      401 | ok 403 403 404  | ok 403 403 404
POST    /api/v1/watchlists/{id}/shares                      401 | ok 403 403 404  | ok 403 403 404
DELETE  /api/v1/watchlists/{id}/shares/{user}               401 | ok 403 403 404  | ok 403 403 404
`
