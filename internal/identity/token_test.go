// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestATokenWorksUntilItIsRevokedOrExpires(t *testing.T) {
	s, repo, clk, admin := setUp(t)
	tok, raw, err := s.CreateToken(t.Context(), admin, " CI ", []Scope{ScopeWrite, ScopeRead, ScopeRead}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "wf_") || tok.Name != "CI" || !slices.Equal(tok.Scopes, []Scope{ScopeRead, ScopeWrite}) {
		t.Errorf("token = %+v %q, want CI with read and write, as wf_…", tok, raw)
	}
	if strings.Contains(string(repo.tokens[tok.ID].hash), raw[len(raw)-43:]) {
		t.Error("the stored token holds its secret")
	}
	u, scopes, err := s.TokenPrincipal(t.Context(), raw)
	if err != nil || u.ID != admin.ID || !slices.Equal(scopes, []Scope{ScopeRead, ScopeWrite}) {
		t.Fatalf("TokenPrincipal = %+v %v %v", u, scopes, err)
	}
	// The last character of a secret holds 4 of its bits, and is A for a sixteenth of them.
	last := "A"
	if strings.HasSuffix(raw, "A") {
		last = "Q"
	}
	for _, bad := range []string{"", "wf_", "wf_zz_x", raw[:len(raw)-1] + last, "xx" + raw[2:], strings.Replace(raw, "_", "-", 1)} {
		if _, _, err := s.TokenPrincipal(t.Context(), bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("TokenPrincipal(%q) = %v, want ErrNotFound", bad, err)
		}
	}

	ann, err := s.CreateUser(t.Context(), admin, "ann", pw, RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(t.Context(), ann, tok.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("ann revoking root's token = %v, want ErrNotFound", err)
	}
	if err := s.RevokeToken(t.Context(), admin, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.TokenPrincipal(t.Context(), raw); !errors.Is(err, ErrNotFound) {
		t.Errorf("a revoked token = %v, want ErrNotFound", err)
	}
	if ts, _ := s.Tokens(t.Context(), admin); len(ts) != 0 {
		t.Errorf("tokens after revoking = %+v, want none", ts)
	}

	if _, _, err := s.CreateToken(t.Context(), admin, "old", []Scope{ScopeRead}, clk.Now().UnixMilli()); err == nil {
		t.Error("a token expiring now was made")
	}
	_, raw, err = s.CreateToken(t.Context(), admin, "day", []Scope{ScopeRead}, clk.Now().Add(24*time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(24 * time.Hour)
	if _, _, err := s.TokenPrincipal(t.Context(), raw); !errors.Is(err, ErrNotFound) {
		t.Errorf("an expired token = %v, want ErrNotFound", err)
	}
}

func TestTheAdminScopeIsAnAdminsAndLapsesWithTheRole(t *testing.T) {
	s, _, _, admin := setUp(t)
	ann, err := s.CreateUser(t.Context(), admin, "ann", pw, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := s.CreateUser(t.Context(), admin, "bob", pw, RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateToken(t.Context(), bob, "x", []Scope{ScopeAdmin}, 0); !errors.Is(err, ErrForbidden) {
		t.Errorf("a member's admin token = %v, want ErrForbidden", err)
	}
	var v *ValidationError
	for _, scopes := range [][]Scope{nil, {"owner"}} {
		if _, _, err := s.CreateToken(t.Context(), bob, "x", scopes, 0); !errors.As(err, &v) || v.Field != "body.scopes" {
			t.Errorf("scopes %q = %v, want a body.scopes ValidationError", scopes, err)
		}
	}
	_, raw, err := s.CreateToken(t.Context(), ann, "ops", []Scope{ScopeRead, ScopeAdmin}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetRole(t.Context(), admin, ann.ID, RoleMember, ann.Version); err != nil {
		t.Fatal(err)
	}
	if _, scopes, err := s.TokenPrincipal(t.Context(), raw); err != nil || !slices.Equal(scopes, []Scope{ScopeRead}) {
		t.Errorf("a demoted admin's token = %v, %v; want read only", scopes, err)
	}
}

func TestATokensLastUseIsStoredAtMostOnceAMinute(t *testing.T) {
	s, repo, clk, admin := setUp(t)
	tok, raw, err := s.CreateToken(t.Context(), admin, "CI", []Scope{ScopeRead}, 0)
	if err != nil {
		t.Fatal(err)
	}
	first := clk.Now().UnixMilli()
	use := func() int64 {
		t.Helper()
		if _, _, err := s.TokenPrincipal(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
		return repo.tokens[tok.ID].LastUsed
	}
	if got := use(); got != first {
		t.Errorf("last used = %d, want %d", got, first)
	}
	clk.Advance(30 * time.Second)
	if got := use(); got != first {
		t.Errorf("last used 30 s later = %d, want still %d", got, first)
	}
	clk.Advance(30 * time.Second)
	if got := use(); got != clk.Now().UnixMilli() {
		t.Errorf("last used a minute later = %d, want now", got)
	}
}
