// SPDX-License-Identifier: AGPL-3.0-only

// Package webhooksig signs and verifies webhook deliveries using the Standard
// Webhooks scheme (https://www.standardwebhooks.com/): the signed content is
// "{webhook-id}.{webhook-timestamp}.{body}", the MAC is HMAC-SHA256, and the
// webhook-signature header carries one or more space-separated "v1,<base64>"
// values so secrets can be rotated with an overlap period.
package webhooksig

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SecretPrefix marks a Standard Webhooks secret; the rest is standard base64.
const SecretPrefix = "whsec_"

// DefaultTolerance is how far webhook-timestamp may be from the receiver's
// clock, in either direction, before the delivery is rejected as a replay.
const DefaultTolerance = 5 * time.Minute

// Header names defined by Standard Webhooks.
const (
	HeaderID        = "webhook-id"
	HeaderTimestamp = "webhook-timestamp"
	HeaderSignature = "webhook-signature"
)

var (
	// ErrMissingHeader is returned when id, timestamp or signature is empty.
	ErrMissingHeader = errors.New("webhooksig: missing webhook header")
	// ErrInvalidTimestamp is returned for a malformed or out-of-tolerance timestamp.
	ErrInvalidTimestamp = errors.New("webhooksig: timestamp invalid or outside tolerance")
	// ErrNoMatchingSignature is returned when no v1 signature matches.
	ErrNoMatchingSignature = errors.New("webhooksig: no matching signature")
)

// NewSecret returns a fresh 32-byte secret in "whsec_<base64>" form.
// Show it to the user once; store only the encrypted form.
func NewSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate webhook secret: %w", err)
	}
	return SecretPrefix + base64.StdEncoding.EncodeToString(b), nil
}

// DecodeSecret turns "whsec_<base64>" into the raw HMAC key.
func DecodeSecret(s string) ([]byte, error) {
	raw, ok := strings.CutPrefix(s, SecretPrefix)
	if !ok {
		return nil, fmt.Errorf("webhooksig: secret must start with %q", SecretPrefix)
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("webhooksig: decode secret: %w", err)
	}
	if len(key) < 16 {
		return nil, errors.New("webhooksig: secret too short")
	}
	return key, nil
}

// Sign returns the "v1,<base64>" signature for one delivery. id must be the
// stable outbox idempotency key so that every retry carries the same id.
func Sign(key []byte, id string, ts int64, body []byte) string {
	return "v1," + base64.StdEncoding.EncodeToString(mac(key, id, ts, body))
}

// SignHeader signs with every active key (several during rotation) and returns
// the space-separated webhook-signature header value.
func SignHeader(keys [][]byte, id string, ts int64, body []byte) string {
	sigs := make([]string, 0, len(keys))
	for _, k := range keys {
		sigs = append(sigs, Sign(k, id, ts, body))
	}
	return strings.Join(sigs, " ")
}

// Verify checks a delivery the way a receiver should: all headers present,
// timestamp within tolerance of now (both directions), and at least one v1
// signature matching under constant-time comparison. Unknown versions are skipped.
func Verify(key []byte, id, timestamp, signatureHeader string, body []byte, now time.Time, tolerance time.Duration) error {
	if id == "" || timestamp == "" || signatureHeader == "" {
		return ErrMissingHeader
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return ErrInvalidTimestamp
	}
	skew := now.Unix() - ts
	if skew < 0 {
		skew = -skew
	}
	if time.Duration(skew)*time.Second > tolerance {
		return ErrInvalidTimestamp
	}
	want := mac(key, id, ts, body)
	for _, part := range strings.Fields(signatureHeader) {
		version, sig, ok := strings.Cut(part, ",")
		if !ok || version != "v1" {
			continue
		}
		got, err := base64.StdEncoding.DecodeString(sig)
		if err != nil {
			continue
		}
		if hmac.Equal(got, want) {
			return nil
		}
	}
	return ErrNoMatchingSignature
}

func mac(key []byte, id string, ts int64, body []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(id))
	h.Write([]byte{'.'})
	h.Write([]byte(strconv.FormatInt(ts, 10)))
	h.Write([]byte{'.'})
	h.Write(body)
	return h.Sum(nil)
}
