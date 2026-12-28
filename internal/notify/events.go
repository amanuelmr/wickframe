// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Types of the app's own events, which webhook channels subscribe to with
// their events setting; alert.fired goes to the channels an alert names
// (09-api §10).
const (
	SourceDown = "source.down"
	SourceUp   = "source.up"
	// AuthPrefix starts the type of an AuthEvent, followed by its audit
	// action, such as auth.sign_in.
	AuthPrefix = "auth."
)

// EventTypes are the event types a webhook channel can subscribe to.
var EventTypes = []string{SourceDown, SourceUp}

// Event is an event of the app itself, as opposed to an alert's firing.
type Event struct {
	ID     id.ID
	Type   string
	At     int64 // Unix ms
	Source SourceState
	Auth   *AuthEvent // for an auth. event, in place of Source
}

// AuthEvent is a sign-in, or a change to how a user signs in, the subject of
// the auth. events. It never holds a secret.
type AuthEvent struct {
	User    string            `json:"user,omitempty"`
	Action  string            `json:"action"`
	Outcome string            `json:"outcome"`
	IP      string            `json:"ip"`
	Detail  map[string]string `json:"detail,omitempty"`
}

// SourceState is a data source's state, the subject of source.down and
// source.up.
type SourceState struct {
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Connector string `json:"connector"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
}

// Subscribed returns the event types a webhook channel's events setting
// names.
func Subscribed(c Channel) []string {
	var out []string
	for t := range strings.SplitSeq(c.Settings["events"], ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// Emit stores an event, with a delivery to each enabled webhook channel that
// subscribes to its type, whoever owns it.
func (s *ChannelService) Emit(ctx context.Context, ev Event) error {
	cs, err := s.repo.EnabledChannels(ctx, Webhook)
	if err != nil {
		return fmt.Errorf("emit %s: %w", ev.Type, err)
	}
	now := s.clock.Now()
	ev.ID, ev.At = id.New(now), now.UnixMilli()
	var ds []Delivery
	for _, c := range cs {
		if slices.Contains(Subscribed(c), ev.Type) {
			d := id.New(now)
			ds = append(ds, Delivery{ID: d, SystemEvent: ev.ID, Channel: c.ID, Key: ev.ID.String() + ":" + c.ID.String()})
		}
	}
	if len(ds) == 0 {
		return nil
	}
	if err := s.repo.AddSystemEvent(ctx, ev, ds); err != nil {
		return fmt.Errorf("emit %s: %w", ev.Type, err)
	}
	return nil
}

// Record stores an event delivered to no channel, such as an auth. event,
// which only its user should see.
func (s *ChannelService) Record(ctx context.Context, ev Event) error {
	now := s.clock.Now()
	ev.ID, ev.At = id.New(now), now.UnixMilli()
	if err := s.repo.AddSystemEvent(ctx, ev, nil); err != nil {
		return fmt.Errorf("record %s: %w", ev.Type, err)
	}
	return nil
}
