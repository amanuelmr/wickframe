// SPDX-License-Identifier: AGPL-3.0-only

package webhooksig

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Published Standard Webhooks / Svix reference vector.
const (
	vecSecret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw" //nolint:gosec // G101: the published Standard Webhooks test vector
	vecID     = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	vecTS     = int64(1614265330)
	vecBody   = `{"test": 2432232314}`
	vecSig    = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
)

func TestSign_ReferenceVector(t *testing.T) {
	key, err := DecodeSecret(vecSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := Sign(key, vecID, vecTS, []byte(vecBody)); got != vecSig {
		t.Fatalf("Sign = %s, want %s", got, vecSig)
	}
	if err := Verify(key, vecID, strconv.FormatInt(vecTS, 10), vecSig, []byte(vecBody), time.Unix(vecTS, 0), DefaultTolerance); err != nil {
		t.Fatalf("Verify reference vector: %v", err)
	}
}

func TestVerify(t *testing.T) {
	t.Parallel()
	oldSecret, _ := NewSecret()
	newSecret, _ := NewSecret()
	oldKey, _ := DecodeSecret(oldSecret)
	newKey, _ := DecodeSecret(newSecret)
	body := []byte(`{"type":"alert.fired","version":1}`)
	const id = "0193a1b2-evt:0193a1b2-chan"
	now := time.Unix(1_800_000_000, 0)
	ts := now.Unix()
	tsStr := strconv.FormatInt(ts, 10)
	rotated := SignHeader([][]byte{oldKey, newKey}, id, ts, body)

	tests := []struct {
		name    string
		key     []byte
		id, ts  string
		sig     string
		body    []byte
		now     time.Time
		wantErr error
	}{
		{"valid", newKey, id, tsStr, Sign(newKey, id, ts, body), body, now, nil},
		{"rotation: old key matches second-listed value", oldKey, id, tsStr, rotated, body, now, nil},
		{"rotation: new key matches", newKey, id, tsStr, rotated, body, now, nil},
		{"unknown version ignored", newKey, id, tsStr, "v2,xyz " + Sign(newKey, id, ts, body), body, now, nil},
		{"tampered body", newKey, id, tsStr, Sign(newKey, id, ts, body), []byte(`{}`), now, ErrNoMatchingSignature},
		{"different id (replay under new id)", newKey, "other", tsStr, Sign(newKey, id, ts, body), body, now, ErrNoMatchingSignature},
		{"wrong key", oldKey, id, tsStr, Sign(newKey, id, ts, body), body, now, ErrNoMatchingSignature},
		{"too old", newKey, id, tsStr, Sign(newKey, id, ts, body), body, now.Add(6 * time.Minute), ErrInvalidTimestamp},
		{"too far in future", newKey, id, tsStr, Sign(newKey, id, ts, body), body, now.Add(-6 * time.Minute), ErrInvalidTimestamp},
		{"malformed timestamp", newKey, id, "12x", Sign(newKey, id, ts, body), body, now, ErrInvalidTimestamp},
		{"missing signature", newKey, id, tsStr, "", body, now, ErrMissingHeader},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := Verify(tc.key, tc.id, tc.ts, tc.sig, tc.body, tc.now, DefaultTolerance)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Verify err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewSecret(t *testing.T) {
	t.Parallel()
	s, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, SecretPrefix) {
		t.Fatalf("missing prefix: %s", s)
	}
	key, err := DecodeSecret(s)
	if err != nil || len(key) != 32 {
		t.Fatalf("DecodeSecret: len=%d err=%v", len(key), err)
	}
	if _, err := DecodeSecret("nope"); err == nil {
		t.Fatal("expected error for missing prefix")
	}
}
