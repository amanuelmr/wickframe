// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

func TestEveryOperationDeclaresWhoMayCallIt(t *testing.T) {
	api := New(http.NewServeMux(), Services{})
	n := 0
	for path, item := range api.OpenAPI().Paths {
		for _, op := range []*huma.Operation{item.Get, item.Post, item.Put, item.Patch, item.Delete} {
			if op == nil {
				continue
			}
			n++
			if a, _ := op.Metadata["access"].(access); a != public && a != member && a != admin {
				t.Errorf("%s %s declares access %q", op.Method, path, a)
			}
		}
	}
	if n < 30 {
		t.Errorf("checked %d operations, want them all", n)
	}
}

func TestAnOperationThatDeclaresNoAccessIsRefused(t *testing.T) {
	mux := http.NewServeMux()
	api := New(mux, Services{Log: slog.New(slog.DiscardHandler)})
	called := false
	huma.Register(api, huma.Operation{OperationID: "undeclared", Method: http.MethodGet, Path: "/api/v1/undeclared"},
		func(context.Context, *struct{}) (*struct{}, error) { called = true; return &struct{}{}, nil })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/undeclared", nil))
	if rec.Code != http.StatusForbidden || called {
		t.Errorf("an operation with no access = %d, called %v; want 403 without calling it", rec.Code, called)
	}
}
