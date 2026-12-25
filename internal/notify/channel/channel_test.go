// SPDX-License-Identifier: AGPL-3.0-only

package channel

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/notify/webhooksig"
	"github.com/amanuelmr/wickframe/internal/platform/httpx"
)

var t0 = time.UnixMilli(1_767_225_600_000)

var loopback = httpx.Policy{Mode: httpx.ModeServer, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}

// testTransport reaches test servers on loopback over plain http.
func testTransport(telegram string) Transport {
	c := httpx.NewClient(loopback, httpx.ClientOptions{AllowHTTP: true})
	return Transport{HTTPS: c, HTTP: c, Dialer: &net.Dialer{Timeout: time.Second, Control: loopback.Control}, Now: func() time.Time { return t0 }, Telegram: telegram}
}

func notifier(t Transport, k notify.Kind) notify.Notifier {
	for _, n := range Notifiers(t) {
		if n.Kind() == k {
			return n
		}
	}
	panic(k)
}

func message() notify.Message {
	m := notify.Message{Instrument: "fake:DEMO", Timeframe: "1m", Price: 101.5, Values: map[string]float64{"price": 101.5}, Time: t0, FiredAt: t0, AlertID: "a1", EventID: "e1"}
	m.Alert.Name = "@everyone above\r\nBcc: x@example.com"
	return m
}

type received struct {
	header http.Header
	body   []byte
	path   string
}

// receiver answers every request with status and records it.
func receiver(t *testing.T, status int, header http.Header) (*httptest.Server, *[]received) {
	t.Helper()
	var mu sync.Mutex
	var got []received
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, received{r.Header.Clone(), b, r.URL.Path})
		mu.Unlock()
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

const signing = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw" //nolint:gosec // G101: the published Standard Webhooks test vector

// configs returns a working config of each HTTP kind for a receiver at u.
func configs(u string) map[notify.Kind]notify.Config {
	return map[notify.Kind]notify.Config{
		notify.Webhook:  {Settings: map[string]string{"url": u + "/hook", "allowHTTP": "true"}, Secrets: map[string]string{"signingSecret": signing, "headers": "Authorization: Bearer abc"}},
		notify.Telegram: {Settings: map[string]string{"chatID": "42"}, Secrets: map[string]string{"botToken": "123:SECRET"}},
		notify.Discord:  {Secrets: map[string]string{"url": u + "/api/webhooks/1/SECRET"}},
		notify.Ntfy:     {Settings: map[string]string{"server": u, "topic": "alerts", "allowHTTP": "true", "priority": "4"}, Secrets: map[string]string{"token": "tk_SECRET"}},
	}
}

func TestEveryHTTPChannelClassifiesTheReceiversAnswer(t *testing.T) {
	for _, tt := range []struct {
		status    int
		header    http.Header
		ok, perm  bool
		retryFrom time.Duration
	}{
		{status: 200, ok: true},
		{status: 204, ok: true},
		{status: 503, header: http.Header{"Retry-After": {"7"}}, retryFrom: 7 * time.Second},
		{status: 429},
		{status: 408},
		{status: 404, perm: true},
		{status: 401, perm: true},
	} {
		srv, _ := receiver(t, tt.status, tt.header)
		tr := testTransport(srv.URL)
		for k, cfg := range configs(srv.URL) {
			cfg.Key = "e1:c1"
			r := notifier(tr, k).Send(t.Context(), cfg, message())
			if (r.Err == nil) != tt.ok || r.Permanent != tt.perm || r.RetryAfter != tt.retryFrom || r.Status != tt.status {
				t.Errorf("%s answered %d: %+v, want ok %v, permanent %v, retry after %s", k, tt.status, r, tt.ok, tt.perm, tt.retryFrom)
			}
		}
	}
}

func TestAWebhookIsSignedTheStandardWebhooksWay(t *testing.T) {
	srv, got := receiver(t, 200, nil)
	cfg := configs(srv.URL)[notify.Webhook]
	cfg.Key = "e1:c1"
	if r := notifier(testTransport(""), notify.Webhook).Send(t.Context(), cfg, message()); r.Err != nil {
		t.Fatal(r.Err)
	}
	req := (*got)[0]
	key, _ := webhooksig.DecodeSecret(signing)
	h := req.header
	if err := webhooksig.Verify(key, h.Get("webhook-id"), h.Get("webhook-timestamp"), h.Get("webhook-signature"), req.body, t0, webhooksig.DefaultTolerance); err != nil {
		t.Fatalf("signature: %v", err)
	}
	if h.Get("webhook-id") != "e1:c1" || h.Get("webhook-timestamp") != strconv.FormatInt(t0.Unix(), 10) || h.Get("Authorization") != "Bearer abc" {
		t.Errorf("headers %v, want the delivery's key, the send time and the extra header", h)
	}
	var ev event
	if err := json.Unmarshal(req.body, &ev); err != nil || ev.Type != "alert.fired" || ev.Version != 1 || ev.Alert.ID != "a1" || *ev.Price != 101.5 || ev.Message == "" {
		t.Errorf("event %+v, %v", ev, err)
	}
}

func TestAWebhookSendsTheAppsOwnEventSigned(t *testing.T) {
	srv, got := receiver(t, 200, nil)
	cfg := configs(srv.URL)[notify.Webhook]
	cfg.Key = "e2:c1"
	src := notify.SourceState{Slug: "binance", Name: "Binance", Connector: "binance", State: "error", Error: "HTTP 451"}
	msg := notify.Message{Event: &notify.Event{Type: notify.SourceDown, At: t0.UnixMilli(), Source: src}}
	if r := notifier(testTransport(""), notify.Webhook).Send(t.Context(), cfg, msg); r.Err != nil {
		t.Fatal(r.Err)
	}
	req := (*got)[0]
	key, _ := webhooksig.DecodeSecret(signing)
	if err := webhooksig.Verify(key, req.header.Get("webhook-id"), req.header.Get("webhook-timestamp"), req.header.Get("webhook-signature"), req.body, t0, webhooksig.DefaultTolerance); err != nil {
		t.Fatalf("signature: %v", err)
	}
	want := `{"type":"source.down","version":1,"id":"e2:c1","occurredAt":"` + t0.UTC().Format(time.RFC3339Nano) + `","source":{"slug":"binance","name":"Binance","connector":"binance","state":"error","error":"HTTP 451"}}`
	if string(req.body) != want {
		t.Errorf("body\n got %s\nwant %s", req.body, want)
	}
}

func TestAWebhookSubscribesOnlyToKnownEvents(t *testing.T) {
	n := notifier(testTransport(""), notify.Webhook)
	if err := n.Validate(notify.Config{Settings: map[string]string{"events": "source.down, source.up"}}); err != nil {
		t.Errorf("both source events: %v", err)
	}
	if err := n.Validate(notify.Config{Settings: map[string]string{"events": "source.down,alert.fired"}}); err == nil {
		t.Error("alert.fired was taken: it goes to the channels an alert names")
	}
}

func TestMessagesCannotMentionOrInjectHeaders(t *testing.T) {
	srv, got := receiver(t, 200, nil)
	tr := testTransport("")
	cfgs := configs(srv.URL)
	for _, k := range []notify.Kind{notify.Discord, notify.Ntfy} {
		if r := notifier(tr, k).Send(t.Context(), cfgs[k], message()); r.Err != nil {
			t.Fatalf("%s: %v", k, r.Err)
		}
	}
	var d struct {
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal((*got)[0].body, &d); err != nil || d.AllowedMentions.Parse == nil || len(d.AllowedMentions.Parse) != 0 {
		t.Errorf("Discord body %s, want allowed_mentions with no parse", (*got)[0].body)
	}
	n := (*got)[1].header
	if title := n.Get("Title"); strings.ContainsAny(title, "\r\n") || n.Get("Bcc") != "" || n.Get("Authorization") != "Bearer tk_SECRET" || n.Get("Priority") != "4" {
		t.Errorf("ntfy headers %v, want the title on one line, the token and the priority", n)
	}
}

// No failure, including a receiver that echoes the request back, puts a
// secret in the error the dispatcher records and logs.
func TestNoSecretReachesAnError(t *testing.T) {
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, "%s %v %s", r.URL, r.Header, b) //nolint:gosec // G705: a test receiver echoing the request is the point
	}))
	defer echo.Close()
	l, _ := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	refused := "http://" + l.Addr().String()
	_ = l.Close() // nothing listens there now
	strict := httpx.NewClient(httpx.Policy{Mode: httpx.ModeServer}, httpx.ClientOptions{AllowHTTP: true})
	blocked := Transport{HTTPS: strict, HTTP: strict, Dialer: &net.Dialer{Control: httpx.Policy{Mode: httpx.ModeServer}.Control}, Now: time.Now, Telegram: echo.URL}
	secrets := []string{"SECRET", "abc", signing, strings.TrimPrefix(signing, "whsec_"), "pw_SECRET"}

	for name, tc := range map[string]struct {
		tr  Transport
		url string
	}{"echoing 500": {testTransport(echo.URL), echo.URL}, "refused": {testTransport(refused), refused}, "blocked": {blocked, echo.URL}} {
		cfgs := configs(tc.url)
		host, port, _ := net.SplitHostPort(strings.TrimPrefix(tc.url, "http://"))
		if tc.url == echo.URL {
			host, port, _ = smtpServer(t, "550 no such user", false)
		}
		cfgs[notify.Email] = notify.Config{Settings: map[string]string{"host": host, "port": port, "security": "insecure", "username": "ann", "from": "a@example.com", "to": "b@example.com"}, Secrets: map[string]string{"password": "pw_SECRET"}}
		for k, cfg := range cfgs {
			r := notifier(tc.tr, k).Send(t.Context(), cfg, message())
			if r.Err == nil {
				t.Errorf("%s, %s: no error", name, k)
				continue
			}
			for _, s := range secrets {
				if strings.Contains(r.Err.Error(), s) {
					t.Errorf("%s, %s: error %q holds the secret %q", name, k, r.Err, s)
				}
			}
		}
	}
}

func TestChannelsRefuseAddressesTheSSRFPolicyBlocks(t *testing.T) {
	srv, got := receiver(t, 200, nil)
	strict := httpx.NewClient(httpx.Policy{Mode: httpx.ModeServer}, httpx.ClientOptions{AllowHTTP: true})
	tr := Transport{HTTPS: strict, HTTP: strict, Dialer: &net.Dialer{Control: httpx.Policy{Mode: httpx.ModeServer}.Control}, Now: time.Now, Telegram: srv.URL}
	for k, cfg := range configs(srv.URL) {
		if r := notifier(tr, k).Send(t.Context(), cfg, message()); !errors.Is(r.Err, httpx.ErrBlocked) || !r.Permanent {
			t.Errorf("%s: %+v, want blocked for good", k, r)
		}
	}
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	mail := notify.Config{Settings: map[string]string{"host": host, "port": port, "security": "insecure", "from": "a@example.com", "to": "b@example.com"}}
	if r := notifier(tr, notify.Email).Send(t.Context(), mail, message()); !errors.Is(r.Err, httpx.ErrBlocked) || !r.Permanent {
		t.Errorf("email: %+v, want blocked for good", r)
	}
	if len(*got) != 0 {
		t.Errorf("%d requests reached the server", len(*got))
	}
}

func TestPlainHTTPNeedsTheChannelsConsent(t *testing.T) {
	srv, _ := receiver(t, 200, nil)
	tr := testTransport("")
	tr.HTTPS = httpx.NewClient(loopback, httpx.ClientOptions{})
	cfg := configs(srv.URL)[notify.Webhook]
	delete(cfg.Settings, "allowHTTP")
	if r := notifier(tr, notify.Webhook).Send(t.Context(), cfg, message()); !errors.Is(r.Err, httpx.ErrBlocked) {
		t.Errorf("http webhook without allowHTTP: %v, want blocked", r.Err)
	}
	if err := notifier(tr, notify.Webhook).Validate(cfg); err == nil {
		t.Error("Validate passed an http URL without allowHTTP")
	}
}

// smtpServer is a minimal SMTP server that answers RCPT with rcpt and records
// the message.
func smtpServer(t *testing.T, rcpt string, starttls bool) (host, port string, data *strings.Builder) {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	data = &strings.Builder{}
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		r, w := bufio.NewReader(c), bufio.NewWriter(c)
		say := func(s string) { _, _ = w.WriteString(s + "\r\n"); _ = w.Flush() }
		say("220 test")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "EHLO"):
				if starttls {
					say("250-test\r\n250 STARTTLS")
				} else {
					say("250 test")
				}
			case strings.HasPrefix(cmd, "RCPT"):
				say(rcpt)
			case cmd == "DATA":
				say("354 go on")
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					data.WriteString(l)
				}
				say("250 queued")
			case cmd == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	host, port, _ = net.SplitHostPort(l.Addr().String())
	return host, port, data
}

func TestEmailIsSentOverSMTPWithTheSubjectOnOneLine(t *testing.T) {
	host, port, data := smtpServer(t, "250 ok", false)
	cfg := notify.Config{Settings: map[string]string{"host": host, "port": port, "security": "insecure", "from": "a@example.com", "to": "b@example.com"}, Key: "e1:c1"}
	if r := notifier(testTransport(""), notify.Email).Send(t.Context(), cfg, message()); r.Err != nil {
		t.Fatal(r.Err)
	}
	head, body, _ := strings.Cut(data.String(), "\r\n\r\n")
	if strings.Contains(head, "\r\nBcc:") || !strings.Contains(head, "Subject: @everyone aboveBcc: x@example.com: fake:DEMO 1m") || !strings.Contains(body, "fake:DEMO 1m at 101.5") {
		t.Errorf("message:\n%s", data)
	}
}

func TestEmailRetries4xxRepliesButNot5xxOrAMissingSTARTTLS(t *testing.T) {
	for _, tt := range []struct {
		rcpt, security string
		starttls, perm bool
	}{
		{rcpt: "451 try later", security: "insecure"},
		{rcpt: "550 no such user", security: "insecure", perm: true},
		{rcpt: "250 ok", perm: true}, // STARTTLS by default, which the server lacks
	} {
		host, port, _ := smtpServer(t, tt.rcpt, tt.starttls)
		cfg := notify.Config{Settings: map[string]string{"host": host, "port": port, "security": tt.security, "from": "a@example.com", "to": "b@example.com"}}
		if r := notifier(testTransport(""), notify.Email).Send(t.Context(), cfg, message()); r.Err == nil || r.Permanent != tt.perm {
			t.Errorf("%q, security %q: %+v, want an error, permanent %v", tt.rcpt, tt.security, r, tt.perm)
		}
	}
}

func TestRetryAfterIsReadInSecondsOrAsADate(t *testing.T) {
	for v, want := range map[string]time.Duration{
		"120": 2 * time.Minute, "-5": 0, "soon": 0, "": 0, "99999999": maxRetryAfter,
		t0.Add(time.Hour).UTC().Format(http.TimeFormat):  time.Hour,
		t0.Add(-time.Hour).UTC().Format(http.TimeFormat): 0,
	} {
		if got := retryAfter(v, t0); got != want {
			t.Errorf("retryAfter(%q) = %s, want %s", v, got, want)
		}
	}
}

func TestEmailRefusesAPasswordOverAnInsecureConnection(t *testing.T) {
	email := notifier(testTransport(""), notify.Email)
	cfg := notify.Config{Settings: map[string]string{"host": "mail.test", "security": "insecure", "username": "ann"}}
	if err := email.Validate(cfg); err == nil {
		t.Error("insecure with a username is valid, want refused")
	}
	cfg.Settings["security"] = "starttls"
	if err := email.Validate(cfg); err != nil {
		t.Errorf("starttls with a username = %v", err)
	}
}
