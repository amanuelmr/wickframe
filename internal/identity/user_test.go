// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/password"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// cheap keeps the tests fast; the tests that need DefaultParams say so.
var cheap = password.Params{Memory: 64, Time: 1, Threads: 1}

// memRepo is an in-memory Repository holding the unclaimed personal owner, as
// a fresh database does.
type memRepo struct {
	mu        sync.Mutex
	users     map[id.ID]User
	passwords map[id.ID]Password
	tokens    map[id.ID]memToken
	memFactors
}

type memToken struct {
	Token
	hash    []byte
	revoked bool
}

func newMemRepo() *memRepo {
	return &memRepo{
		users:      map[id.ID]User{PersonalOwner: {ID: PersonalOwner, Role: RoleAdmin, Status: StatusSetup, Epoch: 1, Version: 1}},
		passwords:  map[id.ID]Password{},
		tokens:     map[id.ID]memToken{},
		memFactors: newMemFactors(),
	}
}

func (m *memRepo) User(_ context.Context, user id.ID) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[user]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (m *memRepo) UserByName(_ context.Context, key string) (User, Password, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if u.Status == StatusActive && UsernameKey(u.Username) == key {
			return u, m.passwords[u.ID], nil
		}
	}
	return User{}, Password{}, ErrNotFound
}

func (m *memRepo) Users(context.Context) ([]User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []User
	for _, u := range m.users {
		if u.Status == StatusActive {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b User) int { return strings.Compare(UsernameKey(a.Username), UsernameKey(b.Username)) })
	return out, nil
}

func (m *memRepo) Admins(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, u := range m.users {
		if u.Status == StatusActive && u.Role == RoleAdmin {
			n++
		}
	}
	return n, nil
}

func (m *memRepo) taken(u User) bool {
	for _, o := range m.users {
		if o.ID != u.ID && o.Status == StatusActive && UsernameKey(o.Username) == UsernameKey(u.Username) {
			return true
		}
	}
	return false
}

func (m *memRepo) CreateUser(_ context.Context, u User, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.taken(u) {
		return ErrNameTaken
	}
	m.users[u.ID], m.passwords[u.ID] = u, Password{Hash: hash}
	return nil
}

func (m *memRepo) ClaimUser(_ context.Context, u User, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.users[u.ID].Status != StatusSetup {
		return ErrSetupDone
	}
	if m.taken(u) {
		return ErrNameTaken
	}
	m.users[u.ID], m.passwords[u.ID] = u, Password{Hash: hash}
	return nil
}

func (m *memRepo) UpdateUser(_ context.Context, u User, expected int32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.users[u.ID]
	switch {
	case !ok:
		return ErrNotFound
	case old.Version != expected:
		return ErrVersionMismatch
	}
	m.users[u.ID] = u
	return nil
}

func (m *memRepo) SetPassword(_ context.Context, user id.ID, hash string, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.passwords[user] = Password{Hash: hash}
	return nil
}

func (m *memRepo) RecordFailure(_ context.Context, user id.ID) (int32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.passwords[user]
	p.Failures++
	m.passwords[user] = p
	return p.Failures, nil
}

func (m *memRepo) Lock(_ context.Context, user id.ID, until int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.passwords[user]
	p.LockedUntil = max(p.LockedUntil, until)
	m.passwords[user] = p
	return nil
}

const pw = "correct horse battery"

func newService(t *testing.T, repo Repository, clk clock.Clock, p password.Params) *Service {
	t.Helper()
	keys, err := secret.NewKeyring(secret.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewService(repo, clk, p, keys)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// setUp returns a Service whose first admin, "root", is set up.
func setUp(t *testing.T) (*Service, *memRepo, *clock.Fake, User) {
	t.Helper()
	repo, clk := newMemRepo(), clock.NewFake(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC))
	s := newService(t, repo, clk, cheap)
	token, err := s.SetupToken(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	admin, err := s.Setup(t.Context(), token, "root", pw)
	if err != nil {
		t.Fatal(err)
	}
	return s, repo, clk, admin
}

func TestSetupNeedsItsTokenAndMakesThePersonalOwnerTheFirstAdmin(t *testing.T) {
	repo := newMemRepo()
	s := newService(t, repo, clock.NewFake(time.Unix(0, 0)), cheap)
	if required, _ := s.SetupRequired(t.Context()); !required {
		t.Fatal("SetupRequired = false on a fresh database")
	}
	if _, err := s.Setup(t.Context(), "", "root", pw); !errors.Is(err, ErrBadSetupToken) {
		t.Fatalf("Setup before a token was made = %v, want ErrBadSetupToken", err)
	}
	token, err := s.SetupToken(t.Context())
	if err != nil || token == "" {
		t.Fatalf("SetupToken = %q, %v", token, err)
	}
	if _, err := s.Setup(t.Context(), token+"x", "root", pw); !errors.Is(err, ErrBadSetupToken) {
		t.Fatalf("Setup with a wrong token = %v, want ErrBadSetupToken", err)
	}
	var v *ValidationError
	if _, err := s.Setup(t.Context(), token, "root", "short"); !errors.As(err, &v) || v.Field != "body.password" {
		t.Fatalf("Setup with a short password = %v, want a body.password ValidationError", err)
	}
	admin, err := s.Setup(t.Context(), token, "Root", pw)
	if err != nil {
		t.Fatal(err)
	}
	if admin.ID != PersonalOwner || admin.Role != RoleAdmin || admin.Status != StatusActive || admin.Username != "Root" {
		t.Errorf("first admin = %+v, want the active personal owner as admin Root", admin)
	}
	if _, err := s.Setup(t.Context(), token, "other", pw); !errors.Is(err, ErrBadSetupToken) {
		t.Errorf("a second Setup with the used token = %v, want ErrBadSetupToken", err)
	}
	if token, err := s.SetupToken(t.Context()); token != "" || err != nil {
		t.Errorf("SetupToken once an admin exists = %q, %v, want none", token, err)
	}
	if required, _ := s.SetupRequired(t.Context()); required {
		t.Error("SetupRequired = true once an admin exists")
	}
}

func TestAuthenticateFindsTheUserByTheirUsernameInAnyCase(t *testing.T) {
	s, _, _, admin := setUp(t)
	u, err := s.Authenticate(t.Context(), "ROOT", pw)
	if err != nil || u.ID != admin.ID {
		t.Fatalf("Authenticate(ROOT) = %+v, %v", u, err)
	}
	for _, c := range []struct{ user, password string }{{"root", pw + "!"}, {"nobody", pw}, {"", ""}} {
		if _, err := s.Authenticate(t.Context(), c.user, c.password); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("Authenticate(%q, %q) = %v, want ErrBadCredentials", c.user, c.password, err)
		}
	}
}

func TestFailedSignInsLockTheAccountWithBackoff(t *testing.T) {
	s, repo, clk, admin := setUp(t)
	fail := func() {
		t.Helper()
		if _, err := s.Authenticate(t.Context(), "root", "wrong password!"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("a wrong password = %v", err)
		}
	}
	locked := func() time.Duration {
		return time.UnixMilli(repo.passwords[admin.ID].LockedUntil).Sub(clk.Now())
	}
	for range LockAfter - 1 {
		fail()
	}
	if got := locked(); got > 0 {
		t.Fatalf("locked for %v after %d failures, want not locked", got, LockAfter-1)
	}
	fail()
	if got := locked(); got != LockFirst {
		t.Fatalf("locked for %v after %d failures, want %v", got, LockAfter, LockFirst)
	}
	if _, err := s.Authenticate(t.Context(), "root", pw); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("the right password while locked = %v, want ErrBadCredentials", err)
	}
	clk.Advance(LockFirst)
	fail()
	if got := locked(); got != 2*LockFirst {
		t.Fatalf("locked for %v after one more failure, want %v", got, 2*LockFirst)
	}
	for range 10 {
		clk.Advance(LockMax)
		fail()
	}
	if got := locked(); got != LockMax {
		t.Fatalf("locked for %v after many failures, want at most %v", got, LockMax)
	}
	clk.Advance(LockMax)
	if _, err := s.Authenticate(t.Context(), "root", pw); err != nil {
		t.Fatalf("the right password once the lock ended = %v", err)
	}
	if p := repo.passwords[admin.ID]; p.Failures != 0 || p.LockedUntil != 0 {
		t.Errorf("after signing in, failures = %d and locked until %d, want both cleared", p.Failures, p.LockedUntil)
	}
}

func TestSigningInRehashesAPasswordHashedWithOtherParameters(t *testing.T) {
	s, repo, clk, admin := setUp(t)
	stronger := password.Params{Memory: 128, Time: 2, Threads: 1}
	s2 := newService(t, repo, clk, stronger)
	if _, err := s2.Authenticate(t.Context(), "root", pw); err != nil {
		t.Fatal(err)
	}
	if got, _, _, _ := password.Parse(repo.passwords[admin.ID].Hash); got != stronger {
		t.Errorf("parameters after signing in = %+v, want %+v", got, stronger)
	}
	if _, err := s.Authenticate(t.Context(), "root", pw); err != nil {
		t.Errorf("the rehashed password = %v", err)
	}
}

func TestChangingThePasswordEndsEverySessionOfTheUser(t *testing.T) {
	s, _, _, admin := setUp(t)
	var v *ValidationError
	if _, err := s.ChangePassword(t.Context(), admin, "not it at all", pw+"2"); !errors.As(err, &v) || v.Field != "body.current" {
		t.Fatalf("ChangePassword with a wrong current password = %v, want a body.current ValidationError", err)
	}
	if _, err := s.ChangePassword(t.Context(), admin, pw, "short"); !errors.As(err, &v) || v.Field != "body.password" {
		t.Fatalf("ChangePassword to a short password = %v, want a body.password ValidationError", err)
	}
	u, err := s.ChangePassword(t.Context(), admin, pw, pw+"2")
	if err != nil {
		t.Fatal(err)
	}
	if u.Epoch != admin.Epoch+1 {
		t.Errorf("epoch = %d, want %d", u.Epoch, admin.Epoch+1)
	}
	if _, err := s.Principal(t.Context(), admin.ID, admin.Epoch); !errors.Is(err, ErrNotFound) {
		t.Errorf("Principal with the old epoch = %v, want ErrNotFound", err)
	}
	if _, err := s.Principal(t.Context(), admin.ID, u.Epoch); err != nil {
		t.Errorf("Principal with the new epoch = %v", err)
	}
	if _, err := s.Authenticate(t.Context(), "root", pw); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("the old password = %v, want ErrBadCredentials", err)
	}
}

func TestOnlyAnAdminManagesUsers(t *testing.T) {
	s, _, _, admin := setUp(t)
	member, err := s.CreateUser(t.Context(), admin, "ann", pw, RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(t.Context(), member, "bob", pw, RoleMember); !errors.Is(err, ErrForbidden) {
		t.Errorf("CreateUser by a member = %v, want ErrForbidden", err)
	}
	if _, err := s.Users(t.Context(), member); !errors.Is(err, ErrForbidden) {
		t.Errorf("Users by a member = %v, want ErrForbidden", err)
	}
	if _, err := s.SetRole(t.Context(), member, member.ID, RoleAdmin, member.Version); !errors.Is(err, ErrForbidden) {
		t.Errorf("SetRole by a member = %v, want ErrForbidden", err)
	}
	if _, err := s.CreateUser(t.Context(), admin, "ANN", pw, RoleMember); !errors.Is(err, ErrNameTaken) {
		t.Errorf("CreateUser of a taken username in another case = %v, want ErrNameTaken", err)
	}
	var v *ValidationError
	for _, name := range []string{"", "has space", "ünïcode", strings.Repeat("a", MaxUsername+1)} {
		if _, err := s.CreateUser(t.Context(), admin, name, pw, RoleMember); !errors.As(err, &v) || v.Field != "body.username" {
			t.Errorf("CreateUser(%q) = %v, want a body.username ValidationError", name, err)
		}
	}
	if _, err := s.CreateUser(t.Context(), admin, "carl", pw, "owner"); !errors.As(err, &v) || v.Field != "body.role" {
		t.Errorf("CreateUser with role owner = %v, want a body.role ValidationError", err)
	}
	us, err := s.Users(t.Context(), admin)
	if err != nil || len(us) != 2 || us[0].Username != "ann" || us[1].Username != "root" {
		t.Errorf("Users = %+v, %v, want ann and root", us, err)
	}
}

func TestChangingARoleEndsTheUsersSessionsAndKeepsAnAdmin(t *testing.T) {
	s, _, _, admin := setUp(t)
	if _, err := s.SetRole(t.Context(), admin, admin.ID, RoleMember, admin.Version); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demoting the last admin = %v, want ErrLastAdmin", err)
	}
	ann, err := s.CreateUser(t.Context(), admin, "ann", pw, RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetRole(t.Context(), admin, ann.ID, RoleAdmin, ann.Version+1); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("SetRole at a stale version = %v, want ErrVersionMismatch", err)
	}
	if _, err := s.SetRole(t.Context(), admin, id.New(time.Now()), RoleAdmin, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetRole of an unknown user = %v, want ErrNotFound", err)
	}
	up, err := s.SetRole(t.Context(), admin, ann.ID, RoleAdmin, ann.Version)
	if err != nil {
		t.Fatal(err)
	}
	if up.Role != RoleAdmin || up.Epoch != ann.Epoch+1 || up.Version != ann.Version+1 {
		t.Errorf("after SetRole = %+v, want admin with epoch and version raised from %+v", up, ann)
	}
	if _, err := s.Principal(t.Context(), ann.ID, ann.Epoch); !errors.Is(err, ErrNotFound) {
		t.Errorf("ann's old session = %v, want ErrNotFound", err)
	}
	if _, err := s.SetRole(t.Context(), up, admin.ID, RoleMember, admin.Version); err != nil {
		t.Errorf("demoting one of two admins = %v", err)
	}
}

func TestResettingAPasswordOnTheHostClearsTheLockAndEndsSessions(t *testing.T) {
	s, repo, _, admin := setUp(t)
	for range LockAfter {
		_, _ = s.Authenticate(t.Context(), "root", "wrong password!")
	}
	if _, err := s.ResetPassword(t.Context(), "nobody", pw+"2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ResetPassword of an unknown user = %v, want ErrNotFound", err)
	}
	var v *ValidationError
	if _, err := s.ResetPassword(t.Context(), "root", "short"); !errors.As(err, &v) {
		t.Errorf("ResetPassword to a short password = %v, want a ValidationError", err)
	}
	u, err := s.ResetPassword(t.Context(), "ROOT", pw+"2")
	if err != nil {
		t.Fatal(err)
	}
	if u.Epoch != admin.Epoch+1 {
		t.Errorf("epoch = %d, want %d", u.Epoch, admin.Epoch+1)
	}
	if _, err := s.Principal(t.Context(), admin.ID, admin.Epoch); !errors.Is(err, ErrNotFound) {
		t.Errorf("a session from before the reset = %v, want ErrNotFound", err)
	}
	if p := repo.passwords[admin.ID]; p.Failures != 0 || p.LockedUntil != 0 {
		t.Errorf("after the reset, failures = %d and locked until %d, want both cleared", p.Failures, p.LockedUntil)
	}
	if _, err := s.Authenticate(t.Context(), "root", pw+"2"); err != nil {
		t.Errorf("the new password = %v", err)
	}
}

func TestAddingAnAdminOnTheHostClaimsTheOwnerFirstAndThenMakesAnother(t *testing.T) {
	repo := newMemRepo()
	s := newService(t, repo, clock.NewFake(time.Unix(0, 0)), cheap)
	first, err := s.AddUser(t.Context(), "root", pw, RoleAdmin)
	if err != nil || first.ID != PersonalOwner || first.Role != RoleAdmin {
		t.Fatalf("the first admin added = %+v, %v; want the personal owner", first, err)
	}
	second, err := s.AddUser(t.Context(), "rescue", pw, RoleAdmin)
	if err != nil || second.ID == PersonalOwner || second.Role != RoleAdmin {
		t.Fatalf("an admin added while one exists = %+v, %v; want a new admin", second, err)
	}
	if n, _ := repo.Admins(t.Context()); n != 2 {
		t.Errorf("admins = %d, want 2", n)
	}
	if _, err := s.AddUser(t.Context(), "Rescue", pw, RoleMember); !errors.Is(err, ErrNameTaken) {
		t.Errorf("adding a taken username = %v, want ErrNameTaken", err)
	}
}

func (m *memRepo) CreateToken(_ context.Context, t Token, hash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[t.ID] = memToken{Token: t, hash: hash}
	return nil
}

func (m *memRepo) Tokens(_ context.Context, user id.ID) ([]Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Token
	for _, t := range m.tokens {
		if t.User == user && !t.revoked {
			out = append(out, t.Token)
		}
	}
	return out, nil
}

func (m *memRepo) Token(_ context.Context, token id.ID) (Token, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[token]
	if !ok || t.revoked {
		return Token{}, nil, ErrNotFound
	}
	return t.Token, t.hash, nil
}

func (m *memRepo) RevokeToken(_ context.Context, user, token id.ID, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[token]
	if !ok || t.revoked || t.User != user {
		return ErrNotFound
	}
	t.revoked = true
	m.tokens[token] = t
	return nil
}

func (m *memRepo) UseToken(_ context.Context, token id.ID, at int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tokens[token]
	t.LastUsed = at
	m.tokens[token] = t
	return nil
}
