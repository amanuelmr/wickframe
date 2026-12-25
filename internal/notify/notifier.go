// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"text/template"
	"text/template/parse"
	"time"
)

// Kind is a kind of channel.
type Kind string

// Channel kinds.
const (
	Webhook  Kind = "webhook"
	Email    Kind = "email"
	Telegram Kind = "telegram"
	Discord  Kind = "discord"
	Ntfy     Kind = "ntfy"
)

// Setting is a text setting of a channel kind. A secret one is kept sealed,
// never returned or logged.
type Setting struct {
	ID       string
	Title    string
	Secret   bool
	Required bool
}

// Config is a channel's settings and opened secrets.
type Config struct {
	Settings map[string]string
	Secrets  map[string]string
	Key      string // the delivery's idempotency key
}

// SendResult is how a send went.
type SendResult struct {
	Status     int // the HTTP status, or 0
	Err        error
	Permanent  bool          // a configuration error, not worth retrying
	RetryAfter time.Duration // what the receiver asked for, or 0
}

// Notifier sends notifications of one channel kind.
type Notifier interface {
	Kind() Kind
	Settings() []Setting
	// Validate checks settings and secrets that are present.
	Validate(cfg Config) error
	Send(ctx context.Context, cfg Config, msg Message) SendResult
}

// Message is what a template sees of an alert firing.
type Message struct {
	Alert      struct{ Name string }
	Instrument string
	Timeframe  string
	Price      float64
	Values     map[string]float64 // by operand: "price" and indicator outputs
	Time       time.Time          // the bar's
	Late       bool
	URL        string
	Template   string `json:"-"`
	// Event, when set, is the app's own event to send instead of a firing.
	Event *Event `json:"-"`
	// Fields the webhook event carries.
	AlertID string    `json:"-"`
	EventID string    `json:"-"`
	FiredAt time.Time `json:"-"`
}

// Template limits.
const (
	maxTemplate  = 2000 // bytes of template source
	maxOutput    = 4 << 10
	renderBudget = 100 * time.Millisecond
)

// DefaultTemplate is the message of an alert with none of its own.
const DefaultTemplate = `{{.Alert.Name}}: {{.Instrument}} {{.Timeframe}} at {{num .Price}}{{if .Late}} (late){{end}}`

var funcs = template.FuncMap{
	"num": func(v float64) string {
		if math.IsNaN(v) {
			return "n/a"
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	},
	"fixed": func(digits int, v float64) string { return strconv.FormatFloat(v, 'f', max(0, min(digits, 12)), 64) },
	"utc":   func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
}

// ParseTemplate checks a message template.
func ParseTemplate(src string) error {
	_, err := parseTemplate(src)
	return err
}

func parseTemplate(src string) (*template.Template, error) {
	if len(src) > maxTemplate {
		return nil, fmt.Errorf("a message template is at most %d bytes", maxTemplate)
	}
	t, err := template.New("message").Funcs(funcs).Option("missingkey=zero").Parse(src)
	if err != nil {
		return nil, err //nolint:wrapcheck // its position and cause are the message
	}
	if len(t.Templates()) > 1 || loops(t.Root) {
		// A loop can run for long without writing, past the output cap.
		return nil, errors.New("a message template may not use range, define, block or template")
	}
	return t, nil
}

// loops reports whether a template tree has a range or calls a template.
func loops(n parse.Node) bool {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return false
		}
		for _, c := range n.Nodes {
			if loops(c) {
				return true
			}
		}
	case *parse.IfNode:
		return loops(n.List) || loops(n.ElseList)
	case *parse.WithNode:
		return loops(n.List) || loops(n.ElseList)
	case *parse.RangeNode, *parse.TemplateNode:
		return true
	}
	return false
}

var errTooLong = errors.New("the message is longer than 4 KiB")

type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if c.Len()+len(p) > maxOutput {
		return 0, errTooLong
	}
	return c.Buffer.Write(p) //nolint:wrapcheck // a bytes.Buffer never fails
}

// Text renders msg with its template, or the default one.
func (m Message) Text() (string, error) {
	src := m.Template
	if src == "" {
		src = DefaultTemplate
	}
	t, err := parseTemplate(src)
	if err != nil {
		return "", fmt.Errorf("message template: %w", err)
	}
	type out struct {
		s   string
		err error
	}
	done := make(chan out, 1)
	go func() {
		var b capped
		err := t.Execute(&b, m)
		done <- out{b.String(), err}
	}()
	select {
	case o := <-done:
		if o.err != nil {
			return "", fmt.Errorf("message template: %w", o.err)
		}
		return o.s, nil
	case <-time.After(renderBudget):
		// The goroutine is abandoned; the output cap bounds what it can do.
		return "", errors.New("message template: took longer than 100 ms")
	}
}
