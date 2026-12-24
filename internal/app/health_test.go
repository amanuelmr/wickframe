// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadyOnlyOnceStartedAndUntilShutdownWhileTheDatabaseAnswers(t *testing.T) {
	h := newHealth()
	ready := func() (int, string) {
		rec := httptest.NewRecorder()
		h.ready(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	var dbErr error
	for _, step := range []struct {
		name string
		do   func()
		code int
		body string
	}{
		{"starting", func() {}, 503, `{"status":"starting"}`},
		{"started", func() { h.started(func(context.Context) error { return dbErr }) }, 200, `{"status":"ready"}`},
		{"database down", func() { dbErr = errors.New("connection refused") }, 503, `{"status":"database: connection refused"}`},
		{"database back", func() { dbErr = nil }, 200, `{"status":"ready"}`},
		{"shutting down", h.stopping, 503, `{"status":"shutting down"}`},
	} {
		step.do()
		if code, body := ready(); code != step.code || body != step.body {
			t.Errorf("%s: /readyz = %d %s, want %d %s", step.name, code, body, step.code, step.body)
		}
	}
}
