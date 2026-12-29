// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/password"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// Errors the identity use cases can fail with.
var (
	ErrNotFound        = errors.New("not found")
	ErrNameTaken       = errors.New("username already used")
	ErrVersionMismatch = errors.New("version mismatch")
	// ErrBadCredentials covers a wrong username or password and a locked
	// account alike, so a sign-in never tells which usernames exist.
	ErrBadCredentials = errors.New("wrong username or password, or too many failed sign-ins")
	ErrForbidden      = errors.New("forbidden")
	ErrLastAdmin      = errors.New("the last admin cannot become a member")
	ErrSetupDone      = errors.New("setup is done")
	ErrBadSetupToken  = errors.New("wrong setup token")
)

// ValidationError reports one invalid input field, located as in the API
// (body.password).
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// Role is what a user may do (FR-USER-05).
type Role string

// Roles.
const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

// Status says whether a user can sign in.
type Status string

// Statuses. The personal owner is StatusSetup until first-run setup claims it.
const (
	StatusActive Status = "active"
	StatusSetup  Status = "setup"
)

// MaxUsername is the longest username, in characters.
const MaxUsername = 64

// Lockout: after LockAfter consecutive failed sign-ins an account is locked for
// LockFirst, doubling with each further failure up to LockMax.
const (
	LockAfter = 5
	LockFirst = time.Minute
	LockMax   = time.Hour
)

// User is an account (03 §5). Epoch is stored in each of the user's sessions;
// raising it ends them all.
type User struct {
	ID        id.ID
	Username  string
	Role      Role
	Status    Status
	Epoch     int32
	Version   int32
	CreatedAt int64 // Unix ms UTC
	UpdatedAt int64
}

// Password is a user's password credential and its failed sign-ins.
type Password struct {
	Hash        string // PHC string
	Failures    int32
	LockedUntil int64 // Unix ms UTC
}

// Repository stores users, their passwords and their API tokens.
type Repository interface {
	TokenRepository
	FactorRepository
	// User returns one, or ErrNotFound.
	User(ctx context.Context, user id.ID) (User, error)
	// UserByName returns the user with a username key and their password, or
	// ErrNotFound.
	UserByName(ctx context.Context, key string) (User, Password, error)
	// Users returns every user but one in StatusSetup, by username key.
	Users(ctx context.Context) ([]User, error)
	// Admins counts active admins.
	Admins(ctx context.Context) (int, error)
	// CreateUser stores a new user with a password. It returns ErrNameTaken.
	CreateUser(ctx context.Context, u User, hash string) error
	// ClaimUser makes a user in StatusSetup u, with a password: it returns
	// ErrSetupDone if the user is not in StatusSetup, or ErrNameTaken.
	ClaimUser(ctx context.Context, u User, hash string) error
	// UpdateUser stores u's role, status and epoch if expected is its stored
	// version, or returns ErrNotFound or ErrVersionMismatch.
	UpdateUser(ctx context.Context, u User, expected int32) error
	// SetPassword replaces a user's password and clears its failures.
	SetPassword(ctx context.Context, user id.ID, hash string, at int64) error
	// RecordFailure counts one more failed sign-in of a user, atomically, and
	// returns how many there have been in a row.
	RecordFailure(ctx context.Context, user id.ID) (int32, error)
	// Lock locks a user until a time, unless they are locked until later.
	Lock(ctx context.Context, user id.ID, until int64) error
}

// Service implements accounts, sign-in and first-run setup (FR-USER-02).
type Service struct {
	repo   Repository
	clock  clock.Clock
	params password.Params
	keys   *secret.Keyring // seals TOTP secrets
	// dummy is checked against for an unknown username, so its sign-in takes
	// as long as a wrong password.
	dummy string

	mu    sync.Mutex
	setup []byte // SHA-256 of the setup token, while setup is required
}

// NewService returns a Service hashing new passwords with params and sealing
// TOTP secrets with keys, which may be nil for a Service that never sets up
// or checks TOTP.
func NewService(repo Repository, clk clock.Clock, params password.Params, keys *secret.Keyring) (*Service, error) {
	dummy, err := password.Hash("unknown user's password", params)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	return &Service{repo: repo, clock: clk, params: params, keys: keys, dummy: dummy}, nil
}

// UsernameKey folds a username for uniqueness and lookup. Usernames are ASCII,
// so the fold is the same in every database.
func UsernameKey(username string) string { return strings.ToLower(username) }

// SetupToken returns a new one-time token for first-run setup, replacing any
// earlier one, or "" if an active admin exists.
func (s *Service) SetupToken(ctx context.Context) (string, error) {
	n, err := s.repo.Admins(ctx)
	if err != nil || n > 0 {
		return "", err //nolint:wrapcheck // the store names the operation
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("setup token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(token))
	s.mu.Lock()
	s.setup = sum[:]
	s.mu.Unlock()
	return token, nil
}

// SetupRequired reports whether no active admin exists yet.
func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	n, err := s.repo.Admins(ctx)
	return n == 0, err //nolint:wrapcheck // the store names the operation
}

// Setup makes the first admin, given the setup token. The admin takes over the
// personal owner, and with it everything made in personal mode.
func (s *Service) Setup(ctx context.Context, token, username, pass string) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := sha256.Sum256([]byte(token))
	if s.setup == nil || subtle.ConstantTimeCompare(sum[:], s.setup) != 1 {
		return User{}, ErrBadSetupToken
	}
	u, hash, err := s.newUser(PersonalOwner, username, pass, RoleAdmin)
	if err != nil {
		return User{}, err
	}
	if err := s.repo.ClaimUser(ctx, u, hash); err != nil {
		return User{}, fmt.Errorf("setup: %w", err)
	}
	s.setup = nil
	return s.repo.User(ctx, u.ID) //nolint:wrapcheck // the store names the operation
}

// ActiveUser returns the active user with a username, or ErrNotFound.
func (s *Service) ActiveUser(ctx context.Context, username string) (User, error) {
	u, _, err := s.repo.UserByName(ctx, UsernameKey(username))
	if err == nil && u.Status != StatusActive {
		err = ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("user %q: %w", username, err)
	}
	return u, nil
}

// Authenticate returns the active user with username and password. After
// LockAfter consecutive failures the account is locked, with backoff; a locked
// account fails as a wrong password does.
func (s *Service) Authenticate(ctx context.Context, username, pass string) (User, error) {
	u, pw, err := s.repo.UserByName(ctx, UsernameKey(username))
	if errors.Is(err, ErrNotFound) || err == nil && u.Status != StatusActive {
		_, _, _ = password.Check(pass, s.dummy, s.params)
		return User{}, ErrBadCredentials
	}
	if err != nil {
		return User{}, fmt.Errorf("authenticate: %w", err)
	}
	now := s.clock.Now()
	if pw.LockedUntil > now.UnixMilli() {
		return User{}, ErrBadCredentials
	}
	ok, stale, err := password.Check(pass, pw.Hash, s.params)
	if err != nil {
		return User{}, fmt.Errorf("authenticate %s: %w", u.ID, err)
	}
	if !ok {
		failures, err := s.repo.RecordFailure(ctx, u.ID)
		if err != nil {
			return User{}, fmt.Errorf("authenticate %s: %w", u.ID, err)
		}
		if failures >= LockAfter {
			lock := min(LockFirst<<min(failures-LockAfter, 16), LockMax)
			if err := s.repo.Lock(ctx, u.ID, now.Add(lock).UnixMilli()); err != nil {
				return User{}, fmt.Errorf("authenticate %s: %w", u.ID, err)
			}
		}
		return User{}, ErrBadCredentials
	}
	if stale || pw.Failures > 0 {
		hash := pw.Hash
		if stale {
			if hash, err = password.Hash(pass, s.params); err != nil {
				return User{}, fmt.Errorf("rehash password: %w", err)
			}
		}
		if err := s.repo.SetPassword(ctx, u.ID, hash, now.UnixMilli()); err != nil {
			return User{}, fmt.Errorf("authenticate %s: %w", u.ID, err)
		}
	}
	return u, nil
}

// Principal returns the active user a session with epoch belongs to, or
// ErrNotFound if the user is gone or the session was ended.
func (s *Service) Principal(ctx context.Context, user id.ID, epoch int32) (User, error) {
	u, err := s.repo.User(ctx, user)
	if err != nil {
		return User{}, fmt.Errorf("principal: %w", err)
	}
	if u.Status != StatusActive || u.Epoch != epoch {
		return User{}, ErrNotFound
	}
	return u, nil
}

// ChangePassword replaces actor's password, given the current one, and ends
// every session of theirs. It returns the user with their new epoch.
func (s *Service) ChangePassword(ctx context.Context, actor User, current, pass string) (User, error) {
	if err := validPassword("body.password", pass); err != nil {
		return User{}, err
	}
	if _, err := s.Authenticate(ctx, actor.Username, current); err != nil {
		if errors.Is(err, ErrBadCredentials) {
			return User{}, &ValidationError{Field: "body.current", Message: "is not your password"}
		}
		return User{}, err
	}
	hash, err := password.Hash(pass, s.params)
	if err != nil {
		return User{}, fmt.Errorf("hash password: %w", err)
	}
	if err := s.repo.SetPassword(ctx, actor.ID, hash, s.clock.Now().UnixMilli()); err != nil {
		return User{}, fmt.Errorf("change password: %w", err)
	}
	return s.EndSessions(ctx, actor)
}

// EndSessions ends every session of actor's by raising their epoch, and
// returns them with it.
func (s *Service) EndSessions(ctx context.Context, actor User) (User, error) {
	u, err := s.repo.User(ctx, actor.ID)
	if err != nil {
		return User{}, fmt.Errorf("end sessions: %w", err)
	}
	return s.update(ctx, u)
}

// Users returns every user, for an admin.
func (s *Service) Users(ctx context.Context, actor User) ([]User, error) {
	if actor.Role != RoleAdmin {
		return nil, ErrForbidden
	}
	us, err := s.repo.Users(ctx)
	if err != nil {
		return nil, fmt.Errorf("users: %w", err)
	}
	return us, nil
}

// CreateUser adds an active user, for an admin.
func (s *Service) CreateUser(ctx context.Context, actor User, username, pass string, role Role) (User, error) {
	if actor.Role != RoleAdmin {
		return User{}, ErrForbidden
	}
	return s.createUser(ctx, username, pass, role)
}

// AddUser adds an active user for whoever runs Wickframe on its host, who
// needs no account, so an admin who is locked out can make another. With no
// admin yet, a new admin takes over the personal owner, as first-run setup
// does.
func (s *Service) AddUser(ctx context.Context, username, pass string, role Role) (User, error) {
	if role == RoleAdmin {
		required, err := s.SetupRequired(ctx)
		if err != nil {
			return User{}, err
		}
		if required {
			u, hash, err := s.newUser(PersonalOwner, username, pass, role)
			if err != nil {
				return User{}, err
			}
			if err := s.repo.ClaimUser(ctx, u, hash); err == nil {
				return s.repo.User(ctx, u.ID) //nolint:wrapcheck // the store names the operation
			} else if !errors.Is(err, ErrSetupDone) {
				return User{}, fmt.Errorf("add user: %w", err)
			}
		}
	}
	return s.createUser(ctx, username, pass, role)
}

// ResetPassword gives a user a new password without the current one, for
// whoever runs Wickframe on its host. It clears the lock and ends every
// session of the user.
func (s *Service) ResetPassword(ctx context.Context, username, pass string) (User, error) {
	if err := validPassword("body.password", pass); err != nil {
		return User{}, err
	}
	u, _, err := s.repo.UserByName(ctx, UsernameKey(username))
	if err != nil {
		return User{}, fmt.Errorf("reset password: %w", err)
	}
	hash, err := password.Hash(pass, s.params)
	if err != nil {
		return User{}, fmt.Errorf("hash password: %w", err)
	}
	if err := s.repo.SetPassword(ctx, u.ID, hash, s.clock.Now().UnixMilli()); err != nil {
		return User{}, fmt.Errorf("reset password: %w", err)
	}
	return s.update(ctx, u)
}

func (s *Service) createUser(ctx context.Context, username, pass string, role Role) (User, error) {
	u, hash, err := s.newUser(id.New(s.clock.Now()), username, pass, role)
	if err != nil {
		return User{}, err
	}
	if err := s.repo.CreateUser(ctx, u, hash); err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return s.repo.User(ctx, u.ID) //nolint:wrapcheck // the store names the operation
}

// SetRole changes a user's role, for an admin, if expected is their version.
// It ends the user's sessions, so their next one starts with the new role.
func (s *Service) SetRole(ctx context.Context, actor User, user id.ID, role Role, expected int32) (User, error) {
	if actor.Role != RoleAdmin {
		return User{}, ErrForbidden
	}
	if role != RoleAdmin && role != RoleMember {
		return User{}, &ValidationError{Field: "body.role", Message: "must be admin or member"}
	}
	u, err := s.repo.User(ctx, user)
	if err != nil || u.Status != StatusActive {
		return User{}, ErrNotFound
	}
	if u.Version != expected {
		return User{}, ErrVersionMismatch
	}
	if u.Role == role {
		return u, nil
	}
	if u.Role == RoleAdmin {
		n, err := s.repo.Admins(ctx)
		if err != nil {
			return User{}, fmt.Errorf("set role: %w", err)
		}
		if n <= 1 {
			return User{}, ErrLastAdmin
		}
	}
	u.Role = role
	return s.update(ctx, u)
}

// update stores u with its epoch and version raised.
func (s *Service) update(ctx context.Context, u User) (User, error) {
	expected := u.Version
	u.Epoch, u.Version, u.UpdatedAt = u.Epoch+1, u.Version+1, s.clock.Now().UnixMilli()
	if err := s.repo.UpdateUser(ctx, u, expected); err != nil {
		return User{}, fmt.Errorf("update user %s: %w", u.ID, err)
	}
	return u, nil
}

func (s *Service) newUser(uid id.ID, username, pass string, role Role) (User, string, error) {
	if err := validUsername(username); err != nil {
		return User{}, "", err
	}
	if role != RoleAdmin && role != RoleMember {
		return User{}, "", &ValidationError{Field: "body.role", Message: "must be admin or member"}
	}
	if err := validPassword("body.password", pass); err != nil {
		return User{}, "", err
	}
	hash, err := password.Hash(pass, s.params)
	if err != nil {
		return User{}, "", fmt.Errorf("hash password: %w", err)
	}
	now := s.clock.Now().UnixMilli()
	return User{ID: uid, Username: username, Role: role, Status: StatusActive, Epoch: 1, Version: 1, CreatedAt: now, UpdatedAt: now}, hash, nil
}

// validUsername allows ASCII letters, digits, '.', '_' and '-', so the
// username key folds the same way in every database.
func validUsername(username string) error {
	ok := username != "" && len(username) <= MaxUsername
	for _, r := range username {
		ok = ok && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-')
	}
	if !ok {
		return &ValidationError{Field: "body.username", Message: fmt.Sprintf("must be 1 to %d letters, digits, '.', '_' or '-'", MaxUsername)}
	}
	return nil
}
