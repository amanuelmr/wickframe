// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// startTOTP sets up root's authenticator app and returns its key.
func startTOTP(t *testing.T, s *Service, u User) []byte {
	t.Helper()
	b32, uri, err := s.StartTOTP(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "otpauth" || parsed.Query().Get("secret") != b32 {
		t.Fatalf("otpauth URI %q does not carry the secret %q", uri, b32)
	}
	key, err := noPadding.DecodeString(b32)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func code(key []byte, at time.Time, steps int64) string {
	return totpCode(key, at.Unix()/TOTPPeriod+steps)
}

func TestTOTPCodeMatchesRFC6238(t *testing.T) {
	// RFC 6238 appendix B, SHA-1, truncated to 6 digits.
	key := []byte("12345678901234567890")
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 20000000000: "353130"} {
		if got := totpCode(key, unix/TOTPPeriod); got != want {
			t.Errorf("code at %d = %s, want %s", unix, got, want)
		}
	}
}

func TestEnableTOTPNeedsACodeAndGivesTenRecoveryCodes(t *testing.T) {
	s, repo, clk, root := setUp(t)
	if _, err := s.EnableTOTP(t.Context(), root, "000000"); !errors.Is(err, ErrTOTPNotStarted) {
		t.Fatalf("EnableTOTP before StartTOTP = %v, want ErrTOTPNotStarted", err)
	}
	key := startTOTP(t, s, root)
	if strings.Contains(repo.totp[root.ID].Secret, noPadding.EncodeToString(key)) {
		t.Fatal("the TOTP secret is stored in the clear")
	}
	if err := s.VerifyTOTP(t.Context(), root.ID, code(key, clk.Now(), 0)); !errors.Is(err, ErrTOTPDisabled) {
		t.Fatalf("VerifyTOTP before enabling = %v, want ErrTOTPDisabled", err)
	}
	wrong := code(key, clk.Now(), 0)
	wrong = wrong[:5] + string('0'+(wrong[5]-'0'+1)%10)
	if _, err := s.EnableTOTP(t.Context(), root, wrong); !errors.Is(err, ErrBadCode) {
		t.Fatalf("EnableTOTP with a wrong code = %v, want ErrBadCode", err)
	}
	codes, err := s.EnableTOTP(t.Context(), root, code(key, clk.Now(), 0))
	if err != nil || len(codes) != RecoveryCodes {
		t.Fatalf("EnableTOTP = %d codes, %v; want %d", len(codes), err, RecoveryCodes)
	}
	if on, left, _ := s.TOTPState(t.Context(), root.ID); !on || left != RecoveryCodes {
		t.Fatalf("TOTPState = %v, %d", on, left)
	}
	if _, _, err := s.StartTOTP(t.Context(), root); !errors.Is(err, ErrTOTPEnabled) {
		t.Fatalf("StartTOTP when enabled = %v, want ErrTOTPEnabled", err)
	}
	// The code that enabled it is spent.
	if err := s.VerifyTOTP(t.Context(), root.ID, code(key, clk.Now(), 0)); !errors.Is(err, ErrBadCode) {
		t.Fatalf("VerifyTOTP with the enabling code = %v, want ErrBadCode", err)
	}
}

func TestTOTPRejectsAReplayedStep(t *testing.T) {
	s, _, clk, root := setUp(t)
	key := startTOTP(t, s, root)
	if _, err := s.EnableTOTP(t.Context(), root, code(key, clk.Now(), 0)); err != nil {
		t.Fatal(err)
	}
	clk.Advance(TOTPPeriod * time.Second)
	c := code(key, clk.Now(), 0)
	if err := s.VerifyTOTP(t.Context(), root.ID, c); err != nil {
		t.Fatalf("first use = %v", err)
	}
	if err := s.VerifyTOTP(t.Context(), root.ID, c); !errors.Is(err, ErrBadCode) {
		t.Fatalf("replay = %v, want ErrBadCode", err)
	}
	// Nor an older step still inside the window.
	if err := s.VerifyTOTP(t.Context(), root.ID, code(key, clk.Now(), -1)); !errors.Is(err, ErrBadCode) {
		t.Fatalf("previous step after a newer one = %v, want ErrBadCode", err)
	}
}

func TestTOTPAcceptsOneStepEitherSide(t *testing.T) {
	for _, tc := range []struct {
		steps int64
		ok    bool
	}{{-2, false}, {-1, true}, {1, true}, {2, false}} {
		s, _, clk, root := setUp(t)
		key := startTOTP(t, s, root)
		if _, err := s.EnableTOTP(t.Context(), root, code(key, clk.Now(), -1)); err != nil {
			t.Fatal(err)
		}
		clk.Advance(10 * TOTPPeriod * time.Second)
		err := s.VerifyTOTP(t.Context(), root.ID, code(key, clk.Now(), tc.steps))
		if (err == nil) != tc.ok {
			t.Errorf("code %+d steps away = %v, want accepted %v", tc.steps, err, tc.ok)
		}
	}
}

func TestRecoveryCodesAreSingleUse(t *testing.T) {
	s, repo, clk, root := setUp(t)
	key := startTOTP(t, s, root)
	codes, err := s.EnableTOTP(t.Context(), root, code(key, clk.Now(), 0))
	if err != nil {
		t.Fatal(err)
	}
	for h := range repo.codes[root.ID] {
		if strings.Contains(strings.Join(codes, ""), h) {
			t.Fatal("a recovery code is stored in the clear")
		}
	}
	if err := s.UseRecoveryCode(t.Context(), root.ID, strings.ToUpper(codes[3])); err != nil {
		t.Fatalf("UseRecoveryCode = %v", err)
	}
	if err := s.UseRecoveryCode(t.Context(), root.ID, codes[3]); !errors.Is(err, ErrBadCode) {
		t.Fatalf("UseRecoveryCode again = %v, want ErrBadCode", err)
	}
	if err := s.UseRecoveryCode(t.Context(), root.ID, "aaaa-bbbb-cccc-dddd"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("UseRecoveryCode with a made-up code = %v, want ErrBadCode", err)
	}
	if _, left, _ := s.TOTPState(t.Context(), root.ID); left != RecoveryCodes-1 {
		t.Fatalf("codes left = %d, want %d", left, RecoveryCodes-1)
	}
	fresh, err := s.RegenerateRecoveryCodes(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseRecoveryCode(t.Context(), root.ID, codes[0]); !errors.Is(err, ErrBadCode) {
		t.Fatalf("an old code after regenerating = %v, want ErrBadCode", err)
	}
	if err := s.DisableTOTP(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	if err := s.UseRecoveryCode(t.Context(), root.ID, fresh[0]); !errors.Is(err, ErrTOTPDisabled) {
		t.Fatalf("a code after disabling = %v, want ErrTOTPDisabled", err)
	}
}

func TestOIDCSignInNeverLinksByEmail(t *testing.T) {
	s, _, _, root := setUp(t)
	c := OIDCClaims{Issuer: "https://idp.test", Subject: "u1", Email: "root@example.com", EmailVerified: true, PreferredUsername: "root"}
	if _, _, err := s.SignInOIDC(t.Context(), c, OIDCPolicy{}); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("an unlinked identity with users not made = %v, want ErrNoAccount", err)
	}
	u, created, err := s.SignInOIDC(t.Context(), c, OIDCPolicy{CreateUsers: true})
	if err != nil || !created || u.ID == root.ID || u.Role != RoleMember || u.Username != "root-2" {
		t.Fatalf("SignInOIDC = %+v, %v, %v; want a new member root-2, not root", u, created, err)
	}
	again, created, err := s.SignInOIDC(t.Context(), c, OIDCPolicy{})
	if err != nil || created || again.ID != u.ID {
		t.Fatalf("second SignInOIDC = %+v, %v, %v; want the same user", again, created, err)
	}
}

func TestOIDCNewUsersNeedAVerifiedEmailAtAnAllowedDomain(t *testing.T) {
	s, _, _, _ := setUp(t)
	policy := OIDCPolicy{CreateUsers: true, AllowedDomains: []string{"Example.com"}}
	for _, tc := range []struct {
		email    string
		verified bool
		ok       bool
	}{
		{"a@example.com", true, true},
		{"b@EXAMPLE.COM", true, true},
		{"c@example.com", false, false},
		{"d@evil.com", true, false},
		{"e@example.com.evil.com", true, false},
		{"", true, false},
	} {
		_, _, err := s.SignInOIDC(t.Context(), OIDCClaims{Issuer: "https://idp.test", Subject: tc.email + "x", Email: tc.email, EmailVerified: tc.verified}, policy)
		if (err == nil) != tc.ok {
			t.Errorf("%q verified %v = %v, want allowed %v", tc.email, tc.verified, err, tc.ok)
		}
	}
}

func TestLinkingAnIdentityTakenByAnotherUserFails(t *testing.T) {
	s, _, _, root := setUp(t)
	c := OIDCClaims{Issuer: "https://idp.test", Subject: "u1"}
	if _, err := s.LinkOIDC(t.Context(), root, c); err != nil {
		t.Fatal(err)
	}
	member, err := s.CreateUser(t.Context(), root, "member", pw, RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkOIDC(t.Context(), member, c); !errors.Is(err, ErrIdentityTaken) {
		t.Fatalf("LinkOIDC of root's identity = %v, want ErrIdentityTaken", err)
	}
	if _, err := s.AdminLinkOIDC(t.Context(), member, member.ID, "https://idp.test", "u2"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("AdminLinkOIDC by a member = %v, want ErrForbidden", err)
	}
	if u, _, err := s.SignInOIDC(t.Context(), c, OIDCPolicy{}); err != nil || u.ID != root.ID {
		t.Fatalf("SignInOIDC = %v, %v; want root", u.Username, err)
	}
}

func TestPasskeyCounterThatGoesBackIsAClone(t *testing.T) {
	s, _, _, root := setUp(t)
	p, err := s.AddPasskey(t.Context(), root, []byte("cred"), []byte("{}"), 5, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPasskey(t.Context(), root, []byte("cred"), []byte("{}"), 0, "again"); !errors.Is(err, ErrPasskeyTaken) {
		t.Fatalf("AddPasskey of a registered credential = %v, want ErrPasskeyTaken", err)
	}
	for _, count := range []uint32{5, 4, 0} {
		if err := s.UsePasskey(t.Context(), p, count, nil); !errors.Is(err, ErrPasskeyCloned) {
			t.Errorf("UsePasskey at count %d after 5 = %v, want ErrPasskeyCloned", count, err)
		}
	}
	if err := s.UsePasskey(t.Context(), p, 6, nil); err != nil {
		t.Fatalf("UsePasskey at 6 = %v", err)
	}
	// p still says 5: a second sign-in racing the first.
	if err := s.UsePasskey(t.Context(), p, 6, nil); !errors.Is(err, ErrPasskeyCloned) {
		t.Fatalf("a stale UsePasskey = %v, want ErrPasskeyCloned", err)
	}
	zero, err := s.AddPasskey(t.Context(), root, []byte("synced"), nil, 0, "phone")
	if err != nil {
		t.Fatal(err)
	}
	// Synced passkeys always say 0.
	if err := s.UsePasskey(t.Context(), zero, 0, nil); err != nil {
		t.Fatalf("UsePasskey of a counterless passkey = %v", err)
	}
}
