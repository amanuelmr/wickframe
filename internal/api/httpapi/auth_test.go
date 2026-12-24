// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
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

func TestTheClientIsTakenFromXForwardedForOnlyBehindATrustedProxy(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	for _, c := range []struct {
		name, remote string
		xff          []string
		want         string
	}{
		{"no proxy", "203.0.113.7:5000", nil, "203.0.113.7"},
		{"an untrusted client's own header counts for nothing", "203.0.113.7:5000", []string{"198.51.100.1"}, "203.0.113.7"},
		{"behind a trusted proxy", "10.0.0.2:443", []string{"198.51.100.1"}, "198.51.100.1"},
		{"entries the client wrote, left of the proxy's, are skipped", "10.0.0.2:443", []string{"192.0.2.66, 198.51.100.1"}, "198.51.100.1"},
		{"through two trusted proxies", "10.0.0.2:443", []string{"198.51.100.1, 10.0.0.3"}, "198.51.100.1"},
		{"headers sent twice are one list", "10.0.0.2:443", []string{"192.0.2.66", "198.51.100.1"}, "198.51.100.1"},
		{"a trusted IPv6 proxy", "[::1]:443", []string{"2001:db8::9"}, "2001:db8::9"},
		{"a malformed entry stops at the last good hop", "10.0.0.2:443", []string{"198.51.100.1, junk"}, "10.0.0.2"},
		{"a trusted proxy with no header is the client", "10.0.0.2:443", nil, "10.0.0.2"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/session", nil)
		r.RemoteAddr = c.remote
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := clientAddr(r, trusted); got != c.want {
			t.Errorf("%s: client = %s, want %s", c.name, got, c.want)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/session", nil)
	r.RemoteAddr, r.Header["X-Forwarded-For"] = "10.0.0.2:443", []string{"198.51.100.1"}
	if got := clientAddr(r, nil); got != "10.0.0.2" {
		t.Errorf("with no trusted proxies, client = %s, want the connection's address", got)
	}
}
