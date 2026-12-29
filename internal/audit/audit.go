// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Action is what happened.
type Action string

// Actions (FR-USER-07).
const (
	SignIn         Action = "sign_in"
	SignOut        Action = "sign_out"
	Setup          Action = "setup"
	PasswordChange Action = "password_change"
	PasswordReset  Action = "password_reset"
	UserCreate     Action = "user_create"
	RoleChange     Action = "role_change"
	TokenCreate    Action = "token_create"
	TokenRevoke    Action = "token_revoke"
	SourceCreate   Action = "source_create"
	SourceUpdate   Action = "source_update"
	SourceDelete   Action = "source_delete"
	ChannelCreate  Action = "channel_create"
	ChannelUpdate  Action = "channel_update"
	ChannelDelete  Action = "channel_delete"
	CandleImport   Action = "candle_import"
	// CorporateActionsImport replaced an instrument's splits and dividends.
	CorporateActionsImport Action = "corporate_actions_import"
	// Reauth confirmed who a signed-in user is, for a change to how they
	// sign in.
	Reauth        Action = "reauth"
	PasskeyAdd    Action = "passkey_add"
	PasskeyRemove Action = "passkey_remove"
	TOTPEnable    Action = "totp_enable"
	TOTPDisable   Action = "totp_disable"
	RecoveryCodes Action = "recovery_codes"
	OIDCLink      Action = "oidc_link"
	OIDCUnlink    Action = "oidc_unlink"
	// Share gave a user access to a layout or watchlist, or changed it.
	Share   Action = "share"
	Unshare Action = "unshare"
)

// Auth reports whether a is a sign-in, or a change to who may sign in as a
// user or with what rights.
func (a Action) Auth() bool {
	switch a {
	case SignIn, SignOut, Setup, PasswordChange, PasswordReset, RoleChange, TokenCreate, TokenRevoke,
		Reauth, PasskeyAdd, PasskeyRemove, TOTPEnable, TOTPDisable, RecoveryCodes, OIDCLink, OIDCUnlink:
		return true
	case UserCreate, Share, Unshare, SourceCreate, SourceUpdate, SourceDelete, ChannelCreate, ChannelUpdate, ChannelDelete, CandleImport, CorporateActionsImport:
	}
	return false
}

// Outcome is whether it succeeded.
type Outcome string

// Outcomes.
const (
	Success Outcome = "success"
	Failure Outcome = "failure"
)

// maxUserAgent is the longest user agent kept, in characters.
const maxUserAgent = 256

// Entry is one event (03 §5). It never holds a secret: no password, token or
// credential, only what names them.
type Entry struct {
	ID        id.ID
	At        int64 // Unix ms UTC
	Actor     id.ID // zero for none, such as a failed sign-in or a command on the host
	Action    Action
	Target    string // what it was done to, such as user:<id> or token:<id>
	IP        string
	UserAgent string
	Outcome   Outcome
	Detail    map[string]string
}

// Repository stores the log. It can only add entries.
type Repository interface {
	// Append adds an entry.
	Append(ctx context.Context, e Entry) error
	// Entries returns up to limit entries before the one with ID before, or
	// the newest when before is zero, newest first.
	Entries(ctx context.Context, before id.ID, limit int) ([]Entry, error)
}

// Service records and reads the log.
type Service struct {
	repo  Repository
	clock clock.Clock
}

// NewService returns a Service.
func NewService(repo Repository, clk clock.Clock) *Service {
	return &Service{repo: repo, clock: clk}
}

// Record adds e, setting its ID and time.
func (s *Service) Record(ctx context.Context, e Entry) error {
	now := s.clock.Now()
	e.ID, e.At = id.New(now), now.UnixMilli()
	if utf8.RuneCountInString(e.UserAgent) > maxUserAgent {
		e.UserAgent = string([]rune(e.UserAgent)[:maxUserAgent])
	}
	if err := s.repo.Append(ctx, e); err != nil {
		return fmt.Errorf("record %s: %w", e.Action, err)
	}
	return nil
}

// Entries returns a page of the log, newest first, before the entry with ID
// before, or from the newest when before is zero.
func (s *Service) Entries(ctx context.Context, before id.ID, limit int) ([]Entry, error) {
	es, err := s.repo.Entries(ctx, before, limit)
	if err != nil {
		return nil, fmt.Errorf("audit entries: %w", err)
	}
	return es, nil
}
