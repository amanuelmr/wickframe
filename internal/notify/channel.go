// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/notify/webhooksig"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// Errors of the channel repository and service.
var (
	ErrNotFound        = errors.New("not found")
	ErrVersionMismatch = errors.New("version mismatch")
)

// ValidationError is a channel field that is not valid.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// Channel is a place to send an owner's notifications to.
type Channel struct {
	ID       id.ID
	Owner    id.ID
	Kind     Kind
	Name     string
	Settings map[string]string
	Secrets  string // sealed JSON of the secret settings, or "" for none
	Enabled  bool
	// Problem is why the last delivery failed for good, until one succeeds.
	Problem   string
	Version   int32
	CreatedAt int64
	UpdatedAt int64
}

// SecretsBinding binds a channel's sealed secrets to its row.
func SecretsBinding(channel id.ID) secret.Binding {
	return secret.Binding{Table: "notification_channels", Column: "secrets", RowID: channel.String()}
}

// DeliveryView is a delivery to a channel as its owner sees it.
type DeliveryView struct {
	ID          id.ID
	Event       id.ID
	Type        string // alert.fired, or the type of the app's own event
	Alert       id.ID  // zero for the app's own event
	AlertName   string
	Channel     id.ID
	ChannelName string // "" for a channel since deleted
	Kind        Kind
	Status      Status
	Attempts    int32
	NextAt      int64
	LastError   string
	CreatedAt   int64
	UpdatedAt   int64
}

// Repository stores channels and deliveries.
type Repository interface {
	Outbox
	// Backlog returns how many deliveries are pending and how many failed for
	// good, the dead letters.
	Backlog(ctx context.Context) (pending, failed int64, err error)
	CreateChannel(ctx context.Context, c Channel) error
	// Channel returns an owner's channel, or ErrNotFound.
	Channel(ctx context.Context, owner, channel id.ID) (Channel, error)
	// ChannelByID returns a channel whoever owns it, or ErrNotFound.
	ChannelByID(ctx context.Context, channel id.ID) (Channel, error)
	// Channels returns an owner's channels, oldest first.
	Channels(ctx context.Context, owner id.ID) ([]Channel, error)
	// UpdateChannel stores c if its stored version is expected: ErrNotFound
	// or ErrVersionMismatch otherwise.
	UpdateChannel(ctx context.Context, c Channel, expected int32) error
	DeleteChannel(ctx context.Context, owner, channel id.ID) error
	// Deliveries returns up to limit of an owner's deliveries to channels
	// before the one with ID before, or the newest when it is zero, newest
	// first, of status unless it is "".
	Deliveries(ctx context.Context, owner id.ID, status Status, alert, before id.ID, limit int) ([]DeliveryView, error)
	// Delivery returns an owner's delivery with its attempts, oldest first.
	Delivery(ctx context.Context, owner, delivery id.ID) (DeliveryView, []Attempt, error)
	// RetryDelivery makes an owner's failed delivery due at now, or returns
	// ErrNotFound.
	RetryDelivery(ctx context.Context, owner, delivery id.ID, now int64) error
	// EnabledChannels returns the enabled channels of a kind, of every owner.
	EnabledChannels(ctx context.Context, kind Kind) ([]Channel, error)
	// AddSystemEvent stores one of the app's own events with its deliveries.
	AddSystemEvent(ctx context.Context, ev Event, deliveries []Delivery) error
}

// ChannelInput is a channel to create, or the changes to one.
type ChannelInput struct {
	Kind     Kind
	Name     string
	Settings map[string]string
	// Secrets are the secret settings to set: on an update, one left out keeps
	// its value and one set to "" is removed.
	Secrets map[string]string
	Enabled bool
}

// MaxName is the longest channel name, in characters.
const MaxName = 100

// ChannelService manages owners' channels.
type ChannelService struct {
	repo      Repository
	keys      *secret.Keyring
	notifiers map[Kind]Notifier
	clock     clock.Clock
	log       *slog.Logger
}

// NewChannelService returns a ChannelService.
func NewChannelService(repo Repository, keys *secret.Keyring, notifiers []Notifier, clk clock.Clock, log *slog.Logger) *ChannelService {
	byKind := make(map[Kind]Notifier, len(notifiers))
	for _, n := range notifiers {
		byKind[n.Kind()] = n
	}
	return &ChannelService{repo: repo, keys: keys, notifiers: byKind, clock: clk, log: log}
}

// Kinds returns the channel kinds with their settings.
func (s *ChannelService) Kinds() []Notifier {
	out := make([]Notifier, 0, len(s.notifiers))
	for _, n := range s.notifiers {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b Notifier) int { return strings.Compare(string(a.Kind()), string(b.Kind())) })
	return out
}

// Create stores a channel. A webhook with no signing secret gets one, which
// is returned once, here.
func (s *ChannelService) Create(ctx context.Context, owner id.ID, in ChannelInput) (Channel, string, error) {
	n := s.notifiers[in.Kind]
	if n == nil {
		return Channel{}, "", &ValidationError{Field: "body.kind", Message: "must be one of webhook, email, telegram, discord or ntfy"}
	}
	now := s.clock.Now()
	c := Channel{ID: id.New(now), Owner: owner, Kind: in.Kind, Enabled: in.Enabled, Version: 1, CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli()}
	secrets := map[string]string{}
	var shown string
	if in.Kind == Webhook && in.Secrets["signingSecret"] == "" {
		var err error
		if shown, err = webhooksig.NewSecret(); err != nil {
			return Channel{}, "", fmt.Errorf("make a signing secret: %w", err)
		}
		secrets["signingSecret"] = shown
	}
	if err := s.apply(n, &c, secrets, in); err != nil {
		return Channel{}, "", err
	}
	if err := s.repo.CreateChannel(ctx, c); err != nil {
		return Channel{}, "", fmt.Errorf("create channel: %w", err)
	}
	return c, shown, nil
}

// Update changes an owner's channel at version expected.
func (s *ChannelService) Update(ctx context.Context, owner, channel id.ID, expected int32, in ChannelInput) (Channel, error) {
	c, err := s.repo.Channel(ctx, owner, channel)
	if err != nil {
		return Channel{}, fmt.Errorf("get channel: %w", err)
	}
	if c.Version != expected {
		return Channel{}, ErrVersionMismatch
	}
	if in.Kind != c.Kind {
		return Channel{}, &ValidationError{Field: "body.kind", Message: "cannot change; make a new channel"}
	}
	secrets, err := s.open(c)
	if err != nil {
		return Channel{}, err
	}
	if err := s.apply(s.notifiers[c.Kind], &c, secrets, in); err != nil {
		return Channel{}, err
	}
	c.Version++
	c.UpdatedAt = s.clock.Now().UnixMilli()
	if err := s.repo.UpdateChannel(ctx, c, expected); err != nil {
		return Channel{}, fmt.Errorf("update channel: %w", err)
	}
	return c, nil
}

// apply checks in against n's settings and sets it on c, merging secrets
// into the ones c has.
func (s *ChannelService) apply(n Notifier, c *Channel, secrets map[string]string, in ChannelInput) error {
	name := strings.TrimSpace(in.Name)
	if l := utf8.RuneCountInString(name); l == 0 || l > MaxName || strings.ContainsFunc(name, unicode.IsControl) {
		return &ValidationError{Field: "body.name", Message: fmt.Sprintf("must be 1 to %d characters, without control characters", MaxName)}
	}
	known := map[string]Setting{}
	for _, st := range n.Settings() {
		known[st.ID] = st
	}
	settings := map[string]string{}
	for k, v := range in.Settings {
		switch st, ok := known[k]; {
		case !ok || st.Secret:
			return &ValidationError{Field: "body.settings." + k, Message: "is not a setting of " + string(n.Kind()) + " channels"}
		case v != "":
			settings[k] = strings.TrimSpace(v)
		}
	}
	for k, v := range in.Secrets {
		switch st, ok := known[k]; {
		case !ok || !st.Secret:
			return &ValidationError{Field: "body.secrets." + k, Message: "is not a secret of " + string(n.Kind()) + " channels"}
		case v == "":
			delete(secrets, k)
		default:
			secrets[k] = v
		}
	}
	for _, st := range n.Settings() {
		have := settings[st.ID] != ""
		if st.Secret {
			have = secrets[st.ID] != ""
		}
		if st.Required && !have {
			field := "body.settings."
			if st.Secret {
				field = "body.secrets."
			}
			return &ValidationError{Field: field + st.ID, Message: "is required"}
		}
	}
	if err := n.Validate(Config{Settings: settings, Secrets: secrets}); err != nil {
		return &ValidationError{Field: "body", Message: err.Error()}
	}
	c.Name, c.Settings, c.Enabled = name, settings, in.Enabled
	c.Secrets = ""
	if len(secrets) > 0 {
		b, err := json.Marshal(secrets)
		if err != nil {
			return fmt.Errorf("encode secrets: %w", err)
		}
		c.Secrets = s.keys.Seal(b, SecretsBinding(c.ID))
	}
	return nil
}

func (s *ChannelService) open(c Channel) (map[string]string, error) {
	secrets := map[string]string{}
	if c.Secrets == "" {
		return secrets, nil
	}
	b, err := s.keys.Open(c.Secrets, SecretsBinding(c.ID))
	if err != nil {
		return nil, fmt.Errorf("open the secrets of channel %s: %w", c.ID, err)
	}
	if err := json.Unmarshal(b, &secrets); err != nil {
		return nil, fmt.Errorf("decode the secrets of channel %s: %w", c.ID, err)
	}
	return secrets, nil
}

// SecretNames returns the names of the secrets a channel has, never their
// values.
func (s *ChannelService) SecretNames(c Channel) []string {
	secrets, err := s.open(c)
	if err != nil {
		s.log.Warn("open a channel's secrets", "channel", c.ID, "err", err)
		return nil
	}
	names := make([]string, 0, len(secrets))
	for k := range secrets {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

// Get returns an owner's channel.
func (s *ChannelService) Get(ctx context.Context, owner, channel id.ID) (Channel, error) {
	c, err := s.repo.Channel(ctx, owner, channel)
	if err != nil {
		return Channel{}, fmt.Errorf("get channel: %w", err)
	}
	return c, nil
}

// List returns an owner's channels.
func (s *ChannelService) List(ctx context.Context, owner id.ID) ([]Channel, error) {
	cs, err := s.repo.Channels(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	return cs, nil
}

// Delete removes an owner's channel; its alerts no longer notify it.
func (s *ChannelService) Delete(ctx context.Context, owner, channel id.ID) error {
	if err := s.repo.DeleteChannel(ctx, owner, channel); err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	return nil
}

// Test sends a test message to an owner's channel, now, without retries.
func (s *ChannelService) Test(ctx context.Context, owner, channel id.ID) (SendResult, error) {
	c, err := s.repo.Channel(ctx, owner, channel)
	if err != nil {
		return SendResult{}, fmt.Errorf("get channel: %w", err)
	}
	cfg, err := s.config(c)
	if err != nil {
		return SendResult{}, err
	}
	now := s.clock.Now()
	cfg.Key = "test:" + id.New(now).String()
	m := Message{Instrument: "test", Timeframe: "1m", Price: 1, Values: map[string]float64{}, Time: now, FiredAt: now, Template: "A test message from Wickframe to {{.Alert.Name}}."}
	m.Alert.Name = c.Name
	return s.notifiers[c.Kind].Send(ctx, cfg, m), nil
}

// Config implements Configs.
func (s *ChannelService) Config(ctx context.Context, channel id.ID) (Kind, Config, error) {
	c, err := s.repo.ChannelByID(ctx, channel)
	if errors.Is(err, ErrNotFound) {
		return "", Config{}, ErrNoChannel
	}
	if err != nil {
		return "", Config{}, fmt.Errorf("get channel: %w", err)
	}
	cfg, err := s.config(c)
	return c.Kind, cfg, err
}

func (s *ChannelService) config(c Channel) (Config, error) {
	secrets, err := s.open(c)
	if err != nil {
		return Config{}, err
	}
	return Config{Settings: c.Settings, Secrets: secrets}, nil
}

// Deliveries returns an owner's deliveries, as Repository.Deliveries.
func (s *ChannelService) Deliveries(ctx context.Context, owner id.ID, status Status, alert, before id.ID, limit int) ([]DeliveryView, error) {
	ds, err := s.repo.Deliveries(ctx, owner, status, alert, before, limit)
	if err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	return ds, nil
}

// Delivery returns an owner's delivery and its attempts.
func (s *ChannelService) Delivery(ctx context.Context, owner, delivery id.ID) (DeliveryView, []Attempt, error) {
	d, as, err := s.repo.Delivery(ctx, owner, delivery)
	if err != nil {
		return DeliveryView{}, nil, fmt.Errorf("get delivery: %w", err)
	}
	return d, as, nil
}

// Retry makes an owner's failed delivery due now, with its idempotency key
// kept, so receivers can drop it if they had it.
func (s *ChannelService) Retry(ctx context.Context, owner, delivery id.ID) error {
	if err := s.repo.RetryDelivery(ctx, owner, delivery, s.clock.Now().UnixMilli()); err != nil {
		return fmt.Errorf("retry delivery: %w", err)
	}
	return nil
}
