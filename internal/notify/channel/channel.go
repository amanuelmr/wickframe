// SPDX-License-Identifier: AGPL-3.0-only

// Package channel sends notifications by webhook, email, Telegram, Discord and
// ntfy, through clients that check every address they reach.
package channel

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/notify/webhooksig"
	"github.com/amanuelmr/wickframe/internal/platform/httpx"
)

// Transport is how notifiers reach receivers: clients and a dialer whose every
// connection is checked against the SSRF policy.
type Transport struct {
	HTTPS  *http.Client // https only
	HTTP   *http.Client // https or http, for a channel that allows it
	Dialer *net.Dialer
	Now    func() time.Time
	// Telegram is the Bot API's base URL; tests point it elsewhere.
	Telegram string
}

// maxResponse caps what is read of a receiver's response.
const maxResponse = 64 << 10

// Notifiers returns a notifier of every kind.
func Notifiers(t Transport) []notify.Notifier {
	if t.Telegram == "" {
		t.Telegram = "https://api.telegram.org"
	}
	return []notify.Notifier{webhook{t}, email{t}, telegram{t}, discord{t}, ntfy{t}}
}

func (t Transport) client(cfg notify.Config) *http.Client {
	if cfg.Settings["allowHTTP"] == "true" {
		return t.HTTP
	}
	return t.HTTPS
}

// post sends a body and classifies the answer. Transport errors are stripped
// of the URL, which may hold a secret.
func (t Transport) post(ctx context.Context, c *http.Client, u string, header http.Header, body []byte) notify.SendResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return notify.SendResult{Err: errors.New("the URL is not valid"), Permanent: true}
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	resp, err := httpx.Do(c, req, maxResponse)
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, httpx.ErrBlocked) {
		return notify.SendResult{Err: err, Permanent: true}
	}
	if errors.Is(err, httpx.ErrBodyTooLarge) {
		err = nil // the status is what counts
	}
	return classify(resp.Status, resp.Header, t.Now(), err)
}

func checkURL(raw string, allowHTTP bool) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "":
		return errors.New("is not a URL")
	case u.Scheme == "https", u.Scheme == "http" && allowHTTP:
		return nil
	case u.Scheme == "http":
		return errors.New("must be https, unless plain http is allowed for the channel")
	default:
		return errors.New("must be an https URL")
	}
}

// oneLine strips what may not go in a header: control characters, CR and LF
// among them.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// cut shortens s to at most n runes.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

type webhook struct{ t Transport }

func (webhook) Kind() notify.Kind { return notify.Webhook }

func (webhook) Settings() []notify.Setting {
	return []notify.Setting{
		{ID: "url", Title: "URL", Required: true},
		{ID: "allowHTTP", Title: "Allow plain http (true or false)"},
		{ID: "signingSecret", Title: "Signing secret (whsec_…), made for you if left empty", Secret: true},
		{ID: "headers", Title: "Extra headers, one Name: value per line", Secret: true},
		{ID: "events", Title: "The app's events to send too, comma-separated: source.down, source.up (admins only)"},
	}
}

func (webhook) Validate(cfg notify.Config) error {
	if u, ok := cfg.Settings["url"]; ok {
		if err := checkURL(u, cfg.Settings["allowHTTP"] == "true"); err != nil {
			return fmt.Errorf("url %w", err)
		}
	}
	if s, ok := cfg.Secrets["signingSecret"]; ok {
		if _, err := webhooksig.DecodeSecret(s); err != nil {
			return errors.New("signingSecret must be a whsec_ secret of at least 24 bytes")
		}
	}
	for _, t := range notify.Subscribed(notify.Channel{Settings: cfg.Settings}) {
		if !slices.Contains(notify.EventTypes, t) {
			return fmt.Errorf("events: %q is not one of %s", t, strings.Join(notify.EventTypes, ", "))
		}
	}
	_, err := extraHeaders(cfg.Secrets["headers"])
	return err
}

// extraHeaders parses "Name: value" lines, refusing the headers Wickframe sets.
func extraHeaders(s string) (http.Header, error) {
	h := http.Header{}
	for line := range strings.Lines(s) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		name = textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(name))
		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			return nil, fmt.Errorf("headers: %q is not Name: value", line)
		}
		switch {
		case strings.HasPrefix(name, "Webhook-"), name == "Content-Type", name == "Content-Length", name == "Host":
			return nil, fmt.Errorf("headers: %s is set by Wickframe", name)
		}
		h.Add(name, oneLine(strings.TrimSpace(value)))
	}
	return h, nil
}

// event is the webhook body (version 1 of alert.fired).
type event struct {
	Type       string             `json:"type"`
	Version    int                `json:"version"`
	ID         string             `json:"id"`
	Alert      eventAlert         `json:"alert"`
	Instrument string             `json:"instrument"`
	Timeframe  string             `json:"timeframe"`
	Price      *float64           `json:"price"`
	Values     map[string]float64 `json:"values"`
	BarTime    time.Time          `json:"barTime"`
	FiredAt    time.Time          `json:"firedAt"`
	Late       bool               `json:"late"`
	Message    string             `json:"message"`
	URL        string             `json:"url,omitempty"`
}

type eventAlert struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// sourceEvent is the webhook body of source.down and source.up, version 1.
type sourceEvent struct {
	Type       string             `json:"type"`
	Version    int                `json:"version"`
	ID         string             `json:"id"`
	OccurredAt time.Time          `json:"occurredAt"`
	Source     notify.SourceState `json:"source"`
}

func (w webhook) Send(ctx context.Context, cfg notify.Config, msg notify.Message) notify.SendResult {
	key, err := webhooksig.DecodeSecret(cfg.Secrets["signingSecret"])
	if err != nil {
		return notify.SendResult{Err: errors.New("the signing secret is not valid"), Permanent: true}
	}
	header, err := extraHeaders(cfg.Secrets["headers"])
	if err != nil {
		return notify.SendResult{Err: err, Permanent: true}
	}
	body, err := webhookBody(cfg.Key, msg)
	if err != nil {
		return notify.SendResult{Err: err, Permanent: true}
	}
	ts := w.t.Now().Unix()
	header.Set("Content-Type", "application/json")
	header.Set(webhooksig.HeaderID, cfg.Key)
	header.Set(webhooksig.HeaderTimestamp, strconv.FormatInt(ts, 10))
	header.Set(webhooksig.HeaderSignature, webhooksig.Sign(key, cfg.Key, ts, body))
	return w.t.post(ctx, w.t.client(cfg), cfg.Settings["url"], header, body)
}

// webhookBody returns the event a webhook posts for msg, with the delivery's
// idempotency key as its ID.
func webhookBody(key string, msg notify.Message) ([]byte, error) {
	if ev := msg.Event; ev != nil {
		body, err := json.Marshal(sourceEvent{Type: ev.Type, Version: 1, ID: key, OccurredAt: time.UnixMilli(ev.At).UTC(), Source: ev.Source})
		if err != nil {
			return nil, fmt.Errorf("encode the event: %w", err)
		}
		return body, nil
	}
	text, err := msg.Text()
	if err != nil {
		return nil, err //nolint:wrapcheck // Text names the template
	}
	values := map[string]float64{}
	for k, v := range msg.Values {
		if v == v { // NaN is not JSON
			values[k] = v
		}
	}
	ev := event{
		Type: "alert.fired", Version: 1, ID: key, Alert: eventAlert{ID: msg.AlertID, Name: msg.Alert.Name},
		Instrument: msg.Instrument, Timeframe: msg.Timeframe, Values: values, BarTime: msg.Time.UTC(),
		FiredAt: msg.FiredAt.UTC(), Late: msg.Late, Message: text, URL: msg.URL,
	}
	if msg.Price == msg.Price {
		ev.Price = &msg.Price
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("encode the event: %w", err)
	}
	return body, nil
}

type email struct{ t Transport }

func (email) Kind() notify.Kind { return notify.Email }

func (email) Settings() []notify.Setting {
	return []notify.Setting{
		{ID: "host", Title: "SMTP host", Required: true},
		{ID: "port", Title: "Port (587 for STARTTLS, 465 for TLS)", Required: true},
		{ID: "security", Title: "starttls, tls or insecure (plaintext)"},
		{ID: "username", Title: "Username"},
		{ID: "password", Title: "Password", Secret: true},
		{ID: "from", Title: "From address", Required: true},
		{ID: "to", Title: "To address", Required: true},
	}
}

func (email) Validate(cfg notify.Config) error {
	if p, ok := cfg.Settings["port"]; ok {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return errors.New("port must be a number from 1 to 65535")
		}
	}
	switch cfg.Settings["security"] {
	case "", "starttls", "tls", "insecure":
	default:
		return errors.New("security must be starttls, tls or insecure")
	}
	if cfg.Settings["security"] == "insecure" && cfg.Settings["username"] != "" {
		return errors.New("insecure security sends no password: it would cross the network in plaintext")
	}
	for _, k := range []string{"from", "to"} {
		if v, ok := cfg.Settings[k]; ok {
			if _, err := mail.ParseAddress(v); err != nil {
				return fmt.Errorf("%s is not an email address", k)
			}
		}
	}
	if strings.ContainsAny(cfg.Settings["host"], " /:\r\n") {
		return errors.New("host must be a host name or address")
	}
	return nil
}

// smtpTimeout bounds a whole SMTP conversation.
const smtpTimeout = 15 * time.Second

func (e email) Send(ctx context.Context, cfg notify.Config, msg notify.Message) notify.SendResult {
	text, err := msg.Text()
	if err != nil {
		return notify.SendResult{Err: err, Permanent: true}
	}
	host, security := cfg.Settings["host"], cfg.Settings["security"]
	from, _ := mail.ParseAddress(cfg.Settings["from"])
	to, _ := mail.ParseAddress(cfg.Settings["to"])
	if from == nil || to == nil {
		return notify.SendResult{Err: errors.New("the from or to address is not valid"), Permanent: true}
	}
	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	conn, err := e.t.Dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, cfg.Settings["port"]))
	if err != nil {
		return notify.SendResult{Err: fmt.Errorf("connect to the SMTP server: %w", err), Permanent: errors.Is(err, httpx.ErrBlocked)}
	}
	defer func() { _ = conn.Close() }()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	tlsConfig := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if security == "tls" {
		conn = tls.Client(conn, tlsConfig)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return smtpResult(err)
	}
	defer func() { _ = c.Close() }()
	if security == "" || security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return notify.SendResult{Err: errors.New("the SMTP server does not offer STARTTLS"), Permanent: true}
		}
		if err := c.StartTLS(tlsConfig); err != nil {
			return smtpResult(err)
		}
	}
	if user := cfg.Settings["username"]; user != "" {
		if err := c.Auth(smtp.PlainAuth("", user, cfg.Secrets["password"], host)); err != nil {
			return smtpResult(err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return smtpResult(err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return smtpResult(err)
	}
	w, err := c.Data()
	if err != nil {
		return smtpResult(err)
	}
	subject := mime(cut(oneLine(msg.Alert.Name+": "+msg.Instrument+" "+msg.Timeframe), 200))
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@wickframe>\r\n",
		from.String(), to.String(), subject, e.t.Now().Format(time.RFC1123Z), cfg.Key)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n"))
	b.WriteString("\r\n")
	if _, err := w.Write([]byte(b.String())); err != nil {
		return smtpResult(err)
	}
	if err := w.Close(); err != nil {
		return smtpResult(err)
	}
	_ = c.Quit()
	return notify.SendResult{}
}

// mime encodes a header value as RFC 2047 when it is not plain ASCII.
func mime(s string) string {
	for _, r := range s {
		if r >= 0x80 {
			return "=?utf-8?b?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
		}
	}
	return s
}

// smtpResult retries 4xx replies and network errors, not 5xx replies.
func smtpResult(err error) notify.SendResult {
	var te *textproto.Error
	if errors.As(err, &te) {
		return notify.SendResult{Err: fmt.Errorf("the SMTP server answered %d %s", te.Code, te.Msg), Permanent: te.Code >= 500}
	}
	return notify.SendResult{Err: fmt.Errorf("SMTP: %w", err)}
}

type telegram struct{ t Transport }

func (telegram) Kind() notify.Kind { return notify.Telegram }

func (telegram) Settings() []notify.Setting {
	return []notify.Setting{
		{ID: "chatID", Title: "Chat ID", Required: true},
		{ID: "botToken", Title: "Bot token", Secret: true, Required: true},
	}
}

func (telegram) Validate(cfg notify.Config) error {
	if t, ok := cfg.Secrets["botToken"]; ok && (t == "" || strings.ContainsAny(t, "/?#@ \r\n")) {
		return errors.New("botToken is not a bot token")
	}
	return nil
}

// telegramMax is the longest message Telegram takes, in characters.
const telegramMax = 4096

func (tg telegram) Send(ctx context.Context, cfg notify.Config, msg notify.Message) notify.SendResult {
	text, err := msg.Text()
	if err != nil {
		return notify.SendResult{Err: err, Permanent: true}
	}
	// Plain text, with no parse mode: nothing in it is markup.
	body, _ := json.Marshal(map[string]any{"chat_id": cfg.Settings["chatID"], "text": cut(text, telegramMax), "link_preview_options": map[string]bool{"is_disabled": true}})
	u := tg.t.Telegram + "/bot" + cfg.Secrets["botToken"] + "/sendMessage"
	return tg.t.post(ctx, tg.t.HTTPS, u, http.Header{"Content-Type": {"application/json"}}, body)
}

type discord struct{ t Transport }

func (discord) Kind() notify.Kind { return notify.Discord }

func (discord) Settings() []notify.Setting {
	return []notify.Setting{{ID: "url", Title: "Webhook URL", Secret: true, Required: true}}
}

func (discord) Validate(cfg notify.Config) error {
	if u, ok := cfg.Secrets["url"]; ok {
		if err := checkURL(u, false); err != nil {
			return fmt.Errorf("url %w", err)
		}
	}
	return nil
}

// discordMax is the longest message content Discord takes, in characters.
const discordMax = 2000

func (d discord) Send(ctx context.Context, cfg notify.Config, msg notify.Message) notify.SendResult {
	text, err := msg.Text()
	if err != nil {
		return notify.SendResult{Err: err, Permanent: true}
	}
	// No mentions, so an alert named @everyone pings nobody.
	body, _ := json.Marshal(map[string]any{"content": cut(text, discordMax), "allowed_mentions": map[string][]string{"parse": {}}})
	return d.t.post(ctx, d.t.HTTPS, cfg.Secrets["url"], http.Header{"Content-Type": {"application/json"}}, body)
}

type ntfy struct{ t Transport }

func (ntfy) Kind() notify.Kind { return notify.Ntfy }

func (ntfy) Settings() []notify.Setting {
	return []notify.Setting{
		{ID: "server", Title: "Server URL", Required: true},
		{ID: "topic", Title: "Topic", Required: true},
		{ID: "priority", Title: "Priority, 1 to 5"},
		{ID: "allowHTTP", Title: "Allow plain http (true or false)"},
		{ID: "token", Title: "Access token", Secret: true},
	}
}

func (ntfy) Validate(cfg notify.Config) error {
	if s, ok := cfg.Settings["server"]; ok {
		if err := checkURL(s, cfg.Settings["allowHTTP"] == "true"); err != nil {
			return fmt.Errorf("server %w", err)
		}
	}
	if t, ok := cfg.Settings["topic"]; ok && (t == "" || strings.ContainsAny(t, "/?#")) {
		return errors.New("topic must be a topic name")
	}
	switch cfg.Settings["priority"] {
	case "", "1", "2", "3", "4", "5":
	default:
		return errors.New("priority must be 1 to 5")
	}
	return nil
}

func (n ntfy) Send(ctx context.Context, cfg notify.Config, msg notify.Message) notify.SendResult {
	text, err := msg.Text()
	if err != nil {
		return notify.SendResult{Err: err, Permanent: true}
	}
	h := http.Header{"Title": {oneLine(cut(msg.Alert.Name, 200))}, "Tags": {"chart_with_upwards_trend"}}
	if p := cfg.Settings["priority"]; p != "" {
		h.Set("Priority", p)
	}
	if msg.URL != "" {
		h.Set("Click", msg.URL)
	}
	if t := cfg.Secrets["token"]; t != "" {
		h.Set("Authorization", "Bearer "+t)
	}
	u := strings.TrimRight(cfg.Settings["server"], "/") + "/" + url.PathEscape(cfg.Settings["topic"])
	return n.t.post(ctx, n.t.client(cfg), u, h, []byte(text))
}

// classify turns an HTTP response into a SendResult.
func classify(status int, header http.Header, now time.Time, err error) notify.SendResult {
	if err != nil {
		return notify.SendResult{Err: err}
	}
	switch {
	case status >= 200 && status < 300:
		return notify.SendResult{Status: status}
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500:
		return notify.SendResult{Status: status, Err: fmt.Errorf("the receiver answered %d", status), RetryAfter: retryAfter(header.Get("Retry-After"), now)}
	default:
		return notify.SendResult{Status: status, Err: fmt.Errorf("the receiver answered %d", status), Permanent: true}
	}
}

// retryAfter reads a Retry-After header, in seconds or as an HTTP date.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if s, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Duration(max(0, min(s, int64(maxRetryAfter/time.Second)))) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(0, min(t.Sub(now), maxRetryAfter))
	}
	return 0
}

// maxRetryAfter caps how long a receiver may ask to be left alone.
const maxRetryAfter = 6 * time.Hour
