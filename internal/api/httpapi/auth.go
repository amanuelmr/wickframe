// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// access is who may call an operation. Every operation declares one in its
// Metadata; one that does not is refused, so access is denied by default.
type access string

const (
	public access = "public" // anyone, signed in or not
	member access = "member" // any signed-in user
	admin  access = "admin"  // a signed-in admin
)

func allow(a access) map[string]any { return map[string]any{"access": a} }

// allowSession is allow(member) for an operation an API token may not call,
// such as one that makes tokens, so a leaked token cannot mint others.
func allowSession() map[string]any { return map[string]any{"access": member, "session": true} }

// allowScope is allow(a) for an operation that needs scope sc, rather than
// read or write, such as the alerts operations.
func allowScope(a access, sc identity.Scope) map[string]any {
	return map[string]any{"access": a, "scope": sc}
}

// RequiredScope is the scope an API token needs to call op: the one it names,
// or else admin for an admin's operation, read to read and write to change;
// none for a public one.
func RequiredScope(op *huma.Operation) identity.Scope {
	if sc, ok := op.Metadata["scope"].(identity.Scope); ok {
		return sc
	}
	switch a, _ := op.Metadata["access"].(access); {
	case a == public:
		return ""
	case a == admin:
		return identity.ScopeAdmin
	case op.Method == http.MethodGet:
		return identity.ScopeRead
	}
	return identity.ScopeWrite
}

// Session keys.
const (
	sessionUser  = "user"
	sessionEpoch = "epoch"
	// sessionAuthAt is when the user last signed in or confirmed who they
	// are, in Unix ms.
	sessionAuthAt = "authAt"
)

// Sign-in and setup attempts allowed per client address and window.
const (
	attempts       = 10
	attemptsWindow = time.Minute
)

type callerKey struct{}

// caller is who makes a request: a user, with the scopes of the API token
// they use, or no scopes for a session, which may do whatever its user may.
type caller struct {
	identity.User
	token  bool
	scopes []identity.Scope
}

type clientKey struct{}

// personal is everyone in personal mode, which has no accounts.
var personal = identity.User{ID: identity.PersonalOwner, Username: "owner", Role: identity.RoleAdmin, Status: identity.StatusActive}

// actor returns the user an operation runs for.
func actor(ctx context.Context) identity.User {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c.User
}

// owner returns the ID whose resources an operation reads and changes.
func owner(ctx context.Context) id.ID { return actor(ctx).ID }

// User returns the ID of the user a request that RequireUser let through is
// of.
func User(ctx context.Context) id.ID { return owner(ctx) }

// authorize resolves the principal of each request and enforces the
// operation's access.
func (s Services) authorize(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		op := ctx.Operation()
		a, _ := op.Metadata["access"].(access)
		sessionOnly, _ := op.Metadata["session"].(bool)
		r, _ := humago.Unwrap(ctx)
		c, signedIn, err := s.caller(ctx.Context(), r)
		if err != nil {
			s.Log.ErrorContext(ctx.Context(), "resolve the signed-in user", logx.KeyErr, err)
			_ = huma.WriteErr(api, ctx, http.StatusInternalServerError, "")
			return
		}
		switch need := RequiredScope(op); {
		case a == "":
			_ = huma.WriteErr(api, ctx, http.StatusForbidden, "this operation declares no access")
			return
		case a != public && !signedIn:
			_ = huma.WriteErr(api, ctx, http.StatusUnauthorized, "sign in first, or send a valid API token")
			return
		case a == admin && c.Role != identity.RoleAdmin:
			_ = huma.WriteErr(api, ctx, http.StatusForbidden, "only an admin may do this")
			return
		case c.token && sessionOnly:
			_ = huma.WriteErr(api, ctx, http.StatusForbidden, "sign in to do this; an API token may not")
			return
		case c.token && need != "" && !slices.Contains(c.scopes, need):
			_ = huma.WriteErr(api, ctx, http.StatusForbidden, "this API token lacks the "+string(need)+" scope")
			return
		}
		if !signedIn {
			c = caller{}
		}
		ctx = huma.WithValue(ctx, callerKey{}, c)
		ctx = huma.WithValue(ctx, userAgentKey{}, r.UserAgent())
		next(huma.WithValue(ctx, clientKey{}, clientAddr(r, s.TrustedProxies)))
	}
}

// caller returns who makes r: the user of its Bearer API token, or else the
// user signed in to its session. In personal mode everyone is the personal
// owner.
func (s Services) caller(ctx context.Context, r *http.Request) (caller, bool, error) {
	if s.Sessions == nil {
		return caller{User: personal}, true, nil
	}
	if raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		u, scopes, err := s.Identity.TokenPrincipal(ctx, raw)
		if errors.Is(err, identity.ErrNotFound) {
			return caller{}, false, nil
		}
		return caller{User: u, token: true, scopes: scopes}, err == nil, err
	}
	uid, err := id.Parse(s.Sessions.GetString(ctx, sessionUser))
	if err != nil {
		return caller{}, false, nil //nolint:nilerr // no user in the session: signed out
	}
	u, err := s.Identity.Principal(ctx, uid, int32(s.Sessions.GetInt(ctx, sessionEpoch))) //nolint:gosec // stored from an int32
	if errors.Is(err, identity.ErrNotFound) {
		// Ended by a password or role change, or the user is gone.
		return caller{}, false, s.Sessions.Destroy(ctx)
	}
	return caller{User: u}, err == nil, err
}

// RequireUser refuses a request with no signed-in user, for the handlers
// outside the API's operations, such as the WebSocket.
func (s Services) RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, signedIn, err := s.caller(r.Context(), r)
		switch {
		case err != nil:
			s.Log.ErrorContext(r.Context(), "resolve the signed-in user", logx.KeyErr, err)
			http.Error(w, "", http.StatusInternalServerError)
		case !signedIn:
			http.Error(w, "sign in first, or send a valid API token", http.StatusUnauthorized)
		case c.token && !slices.Contains(c.scopes, identity.ScopeRead):
			http.Error(w, "this API token lacks the read scope", http.StatusForbidden)
		default:
			ctx := context.WithValue(r.Context(), callerKey{}, c)
			if s.Sessions != nil {
				ctx = context.WithValue(ctx, recheckKey{}, s.recheck(r, c))
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		}
	})
}

type recheckKey struct{}

// SignedIn reports whether the session or API token that a request
// RequireUser let through was made with still lets its user in, so a
// connection that outlives the request can end when it does not.
func SignedIn(ctx context.Context) (bool, error) {
	f, _ := ctx.Value(recheckKey{}).(func(context.Context) (bool, error))
	if f == nil {
		return true, nil // personal mode
	}
	return f(ctx)
}

// recheck returns whether c's token is still valid with the read scope, or
// their session was not signed out, has not expired, and was not ended by a
// password, role or factor change.
func (s Services) recheck(r *http.Request, c caller) func(context.Context) (bool, error) {
	if raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return func(ctx context.Context) (bool, error) {
			_, scopes, err := s.Identity.TokenPrincipal(ctx, raw)
			if errors.Is(err, identity.ErrNotFound) {
				return false, nil
			}
			return err == nil && slices.Contains(scopes, identity.ScopeRead), err
		}
	}
	token := s.Sessions.Token(r.Context())
	return func(ctx context.Context) (bool, error) {
		_, found, err := s.Sessions.Store.(scs.CtxStore).FindCtx(ctx, token)
		if err != nil || !found {
			return false, err //nolint:wrapcheck // the caller only tells failure from no
		}
		_, err = s.Identity.Principal(ctx, c.ID, c.Epoch)
		if errors.Is(err, identity.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}
}

// clientAddr returns the address of the client that made r. Only a request
// from a trusted proxy is from the client its X-Forwarded-For names: the
// rightmost entry that is not itself a trusted proxy, as each proxy appends
// the address it was reached from, and a client can write any entries to the
// left of those.
func clientAddr(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !inAny(trusted, addr) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		addr = hop
		if !inAny(trusted, hop) {
			break
		}
	}
	return addr.String()
}

func inAny(prefixes []netip.Prefix, addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// limiter counts attempts per key in fixed windows: max per every, or else
// attempts per attemptsWindow.
type limiter struct {
	mu    sync.Mutex
	clock clock.Clock
	hits  map[string]window
	max   int
	every time.Duration
}

type window struct {
	start time.Time
	n     int
}

// take records an attempt by key, and returns how long to wait if it is one
// too many.
func (l *limiter) take(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	limit, every := cmp.Or(l.max, attempts), cmp.Or(l.every, attemptsWindow)
	now := l.clock.Now()
	if len(l.hits) > 10_000 {
		for k, w := range l.hits {
			if now.Sub(w.start) >= every {
				delete(l.hits, k)
			}
		}
	}
	w := l.hits[key]
	if now.Sub(w.start) >= every {
		w = window{start: now}
	}
	w.n++
	l.hits[key] = w
	if w.n > limit {
		return w.start.Add(every).Sub(now)
	}
	return 0
}

type user struct {
	ID        string    `json:"id" format:"uuid"`
	Username  string    `json:"username"`
	Role      string    `json:"role" enum:"admin,member"`
	Version   int32     `json:"version" doc:"The stored version, also sent as the ETag."`
	CreatedAt time.Time `json:"createdAt"`
}

func etag(version int32) string { return strconv.Quote(strconv.Itoa(int(version))) }

func toUser(u identity.User) user {
	return user{ID: u.ID.String(), Username: u.Username, Role: string(u.Role), Version: u.Version, CreatedAt: time.UnixMilli(u.CreatedAt).UTC()}
}

type sessionOutput struct {
	Body struct {
		Mode          string `json:"mode" enum:"personal,server" doc:"Personal mode has no accounts: everyone is its owner."`
		SetupRequired bool   `json:"setupRequired" doc:"Server mode has no admin yet: first-run setup makes one."`
		User          *user  `json:"user,omitempty" doc:"The signed-in user; absent when signed out."`
		SignIn        struct {
			OIDC     string `json:"oidc,omitempty" doc:"What the single sign-on button calls the issuer; absent when it is off."`
			Passkeys bool   `json:"passkeys" doc:"Whether passkeys may sign in."`
		} `json:"signIn" doc:"The ways to sign in besides a password, in server mode."`
	}
}

type credentials struct {
	Username string `json:"username" minLength:"1" maxLength:"64"`
	Password string `json:"password" minLength:"1" maxLength:"128"`
	Code     string `json:"code,omitempty" maxLength:"32" doc:"A code from the user's authenticator app, or a recovery code, if they set one up: without it their sign-in is refused with a 401 naming body.code."`
}

type signInInput struct {
	Body credentials
}

type userOutput struct {
	ETag string `header:"ETag"`
	Body user
}

type setupInput struct {
	Body struct {
		Token    string `json:"token" minLength:"1" maxLength:"64" doc:"The setup token the server logged on its first start in server mode."`
		Username string `json:"username" minLength:"1" maxLength:"64"`
		Password string `json:"password" minLength:"1" maxLength:"128"`
	}
}

type passwordInput struct {
	Body struct {
		Current  string `json:"current" minLength:"1" maxLength:"128"`
		Password string `json:"password" minLength:"1" maxLength:"128"`
	}
}

type usersOutput struct {
	Body struct {
		Items []user `json:"items" doc:"By username."`
	}
}

type createUserInput struct {
	Body struct {
		Username string `json:"username" minLength:"1" maxLength:"64"`
		Password string `json:"password" minLength:"1" maxLength:"128"`
		Role     string `json:"role" enum:"admin,member"`
	}
}

type patchUserInput struct {
	ID      string `path:"id" format:"uuid"`
	IfMatch string `header:"If-Match" doc:"The stored version; required."`
	Body    struct {
		Role string `json:"role" enum:"admin,member"`
	}
}

func registerAuth(api huma.API, s Services) {
	limits := &limiter{clock: s.Clock, hits: map[string]window{}}
	codes := &limiter{clock: s.Clock, hits: map[string]window{}, max: codeAttempts, every: codeAttemptsWindow}
	limited := func(ctx context.Context) error {
		if wait := limits.take(ctx.Value(clientKey{}).(string)); wait > 0 { //nolint:forcetypeassert // set by authorize
			return tooMany(wait)
		}
		return nil
	}
	serverOnly := func() error {
		if s.Sessions == nil {
			return huma.Error404NotFound("personal mode has no accounts")
		}
		return nil
	}
	// signIn starts a new session for u, so a session made before sign-in
	// cannot be taken over (fixation).
	signIn := func(ctx context.Context, u identity.User) error {
		if err := s.Sessions.RenewToken(ctx); err != nil {
			return err //nolint:wrapcheck // logged by the caller
		}
		s.Sessions.Put(ctx, sessionUser, u.ID.String())
		s.Sessions.Put(ctx, sessionEpoch, int(u.Epoch))
		s.Sessions.Put(ctx, sessionAuthAt, s.Clock.Now().UnixMilli())
		return nil
	}
	internal := func(ctx context.Context, what string, err error) error {
		s.Log.ErrorContext(ctx, what, logx.KeyErr, err)
		return huma.Error500InternalServerError("")
	}
	h := authHelpers{
		limited: limited, serverOnly: serverOnly, signIn: signIn, internal: internal,
		recent: func(ctx context.Context) error {
			if !s.recentUntil(ctx).After(s.Clock.Now()) {
				return huma.Error403Forbidden("confirm it is you first: sign in again, or enter your password or a code (POST /api/v1/session/reauth)")
			}
			return nil
		},
		code: func(ctx context.Context, u identity.User, code string) error { return s.checkCode(ctx, codes, u, code) },
	}
	registerSecurity(api, s, h)
	registerPasskeys(api, s, h)
	registerOIDC(api, s, h)

	huma.Register(api, huma.Operation{
		OperationID: "getSession",
		Method:      http.MethodGet,
		Path:        "/api/v1/session",
		Summary:     "Get the session",
		Description: "Returns the mode, whether first-run setup is required, and the signed-in user.",
		Tags:        []string{"Session"},
		Metadata:    allow(public),
	}, func(ctx context.Context, _ *struct{}) (*sessionOutput, error) {
		out := &sessionOutput{}
		out.Body.Mode = "personal"
		if s.Sessions != nil {
			out.Body.Mode = "server"
			required, err := s.Identity.SetupRequired(ctx)
			if err != nil {
				return nil, internal(ctx, "read setup state", err)
			}
			out.Body.SetupRequired = required
			if s.OIDC != nil {
				out.Body.SignIn.OIDC = s.OIDC.Name
			}
			out.Body.SignIn.Passkeys = s.Passkeys != nil
		}
		if u := actor(ctx); u.ID != (id.ID{}) {
			body := toUser(u)
			out.Body.User = &body
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "signIn",
		Method:      http.MethodPost,
		Path:        "/api/v1/session",
		Summary:     "Sign in",
		Description: "Signs in with a username and password, in a new session. A wrong username or password and a locked account get the same 401; " +
			strconv.Itoa(identity.LockAfter) + " failures in a row lock an account for a while, longer each time. Each client address has " +
			strconv.Itoa(attempts) + " attempts a minute.",
		Tags:     []string{"Session"},
		Errors:   []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusTooManyRequests},
		Metadata: allow(public),
	}, func(ctx context.Context, in *signInInput) (*userOutput, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		if err := limited(ctx); err != nil {
			return nil, err
		}
		u, err := s.Identity.Authenticate(ctx, in.Body.Username, in.Body.Password)
		switch {
		case errors.Is(err, identity.ErrBadCredentials):
			// Not the username, which is sometimes a password typed in the wrong field.
			s.record(ctx, audit.Entry{Action: audit.SignIn, Outcome: audit.Failure})
			return nil, huma.Error401Unauthorized(identity.ErrBadCredentials.Error())
		case err != nil:
			return nil, internal(ctx, "sign in", err)
		}
		totp, _, err := s.Identity.TOTPState(ctx, u.ID)
		if err != nil {
			return nil, internal(ctx, "read second factor", err)
		}
		if totp && in.Body.Code == "" {
			return nil, huma.NewError(http.StatusUnauthorized, "enter a code from your authenticator app, or a recovery code",
				&huma.ErrorDetail{Location: "body.code", Message: "required"})
		}
		if totp {
			var status huma.StatusError
			if err := h.code(ctx, u, in.Body.Code); errors.As(err, &status) {
				if status.GetStatus() == http.StatusUnauthorized {
					s.record(ctx, audit.Entry{Action: audit.SignIn, Target: "user:" + u.ID.String(), Outcome: audit.Failure, Detail: map[string]string{"reason": "wrong code"}})
				}
				return nil, err
			} else if err != nil {
				return nil, internal(ctx, "check a code", err)
			}
		}
		if err := signIn(ctx, u); err != nil {
			return nil, internal(ctx, "start a session", err)
		}
		s.record(ctx, audit.Entry{Actor: u.ID, Action: audit.SignIn, Target: "user:" + u.ID.String(), Outcome: audit.Success})
		return &userOutput{ETag: etag(u.Version), Body: toUser(u)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "signOut",
		Method:        http.MethodDelete,
		Path:          "/api/v1/session",
		Summary:       "Sign out",
		Description:   "Ends this session at once.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound},
		Metadata:      allowSession(),
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		if err := s.Sessions.Destroy(ctx); err != nil {
			return nil, internal(ctx, "end a session", err)
		}
		s.record(ctx, audit.Entry{Action: audit.SignOut, Target: "user:" + actor(ctx).ID.String(), Outcome: audit.Success})
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "setUp",
		Method:      http.MethodPost,
		Path:        "/api/v1/setup",
		Summary:     "Make the first admin",
		Description: "Makes the first admin with the setup token the server logged, and signs them in. " +
			"The admin takes over everything made in personal mode on this database.",
		Tags:     []string{"Session"},
		Errors:   []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests},
		Metadata: allow(public),
	}, func(ctx context.Context, in *setupInput) (*userOutput, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		if err := limited(ctx); err != nil {
			return nil, err
		}
		u, err := s.Identity.Setup(ctx, in.Body.Token, in.Body.Username, in.Body.Password)
		if errors.Is(err, identity.ErrBadSetupToken) {
			s.record(ctx, audit.Entry{Action: audit.Setup, Outcome: audit.Failure, Detail: map[string]string{"reason": "wrong setup token"}})
		}
		if err != nil {
			return nil, identityError(ctx, s, "set up", err)
		}
		if err := signIn(ctx, u); err != nil {
			return nil, internal(ctx, "start a session", err)
		}
		s.record(ctx, audit.Entry{Actor: u.ID, Action: audit.Setup, Target: "user:" + u.ID.String(), Outcome: audit.Success})
		return &userOutput{ETag: etag(u.Version), Body: toUser(u)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "changePassword",
		Method:        http.MethodPut,
		Path:          "/api/v1/session/password",
		Summary:       "Change your password",
		Description:   "Replaces the signed-in user's password, given the current one. Every other session of theirs ends at once.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound, http.StatusUnprocessableEntity},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *passwordInput) (*struct{}, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		u, err := s.Identity.ChangePassword(ctx, actor(ctx), in.Body.Current, in.Body.Password)
		target := "user:" + actor(ctx).ID.String()
		var invalid *identity.ValidationError
		if errors.As(err, &invalid) && invalid.Field == "body.current" {
			s.record(ctx, audit.Entry{Action: audit.PasswordChange, Target: target, Outcome: audit.Failure, Detail: map[string]string{"reason": "wrong current password"}})
		}
		if err != nil {
			return nil, identityError(ctx, s, "change password", err)
		}
		s.record(ctx, audit.Entry{Action: audit.PasswordChange, Target: target, Outcome: audit.Success})
		if err := signIn(ctx, u); err != nil {
			return nil, internal(ctx, "renew the session", err)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listUsers",
		Method:      http.MethodGet,
		Path:        "/api/v1/users",
		Summary:     "List users",
		Tags:        []string{"Users"},
		Errors:      []int{http.StatusNotFound},
		Metadata:    allow(admin),
	}, func(ctx context.Context, _ *struct{}) (*usersOutput, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		us, err := s.Identity.Users(ctx, actor(ctx))
		if err != nil {
			return nil, identityError(ctx, s, "list users", err)
		}
		out := &usersOutput{}
		out.Body.Items = make([]user, len(us))
		for i, u := range us {
			out.Body.Items[i] = toUser(u)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "createUser",
		Method:        http.MethodPost,
		Path:          "/api/v1/users",
		Summary:       "Add a user",
		Tags:          []string{"Users"},
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		Metadata:      allow(admin),
	}, func(ctx context.Context, in *createUserInput) (*userOutput, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		u, err := s.Identity.CreateUser(ctx, actor(ctx), in.Body.Username, in.Body.Password, identity.Role(in.Body.Role))
		if err != nil {
			return nil, identityError(ctx, s, "create user", err)
		}
		s.record(ctx, audit.Entry{
			Action: audit.UserCreate, Target: "user:" + u.ID.String(), Outcome: audit.Success,
			Detail: map[string]string{"username": u.Username, "role": string(u.Role)},
		})
		return &userOutput{ETag: etag(u.Version), Body: toUser(u)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "updateUser",
		Method:      http.MethodPatch,
		Path:        "/api/v1/users/{id}",
		Summary:     "Change a user's role",
		Description: "Changes a user's role, as a JSON Merge Patch, and ends their sessions, so their next one has the new role. " +
			"The last admin cannot become a member. If-Match must name the stored version: without it the answer is 428, and for another version 412.",
		Tags:     []string{"Users"},
		Errors:   []int{http.StatusNotFound, http.StatusConflict, http.StatusPreconditionFailed, http.StatusPreconditionRequired, http.StatusUnprocessableEntity},
		Metadata: allow(admin),
	}, func(ctx context.Context, in *patchUserInput) (*userOutput, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		uid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no user " + in.ID)
		}
		expected, err := ifMatchVersion(in.IfMatch)
		if err != nil {
			return nil, err
		}
		u, err := s.Identity.SetRole(ctx, actor(ctx), uid, identity.Role(in.Body.Role), expected)
		if err != nil {
			return nil, identityError(ctx, s, "set role", err)
		}
		s.record(ctx, audit.Entry{
			Action: audit.RoleChange, Target: "user:" + u.ID.String(), Outcome: audit.Success,
			Detail: map[string]string{"role": string(u.Role)},
		})
		return &userOutput{ETag: etag(u.Version), Body: toUser(u)}, nil
	})
}

// identityError maps an identity error to a problem.
func identityError(ctx context.Context, s Services, what string, err error) error {
	var v *identity.ValidationError
	switch {
	case errors.As(err, &v):
		return invalidField(v.Field, v.Message, nil)
	case errors.Is(err, identity.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, identity.ErrForbidden), errors.Is(err, identity.ErrBadSetupToken):
		return huma.Error403Forbidden(err.Error())
	case errors.Is(err, identity.ErrNameTaken), errors.Is(err, identity.ErrLastAdmin), errors.Is(err, identity.ErrSetupDone),
		errors.Is(err, identity.ErrIdentityTaken), errors.Is(err, identity.ErrPasskeyTaken), errors.Is(err, identity.ErrTOTPEnabled),
		errors.Is(err, identity.ErrTOTPNotStarted), errors.Is(err, identity.ErrTOTPDisabled):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, identity.ErrVersionMismatch):
		return huma.Error412PreconditionFailed("the user changed elsewhere")
	}
	s.Log.ErrorContext(ctx, what, logx.KeyErr, err)
	return huma.Error500InternalServerError("")
}
