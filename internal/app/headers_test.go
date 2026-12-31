// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"net/http"
	"testing"
)

func TestEveryResponseCarriesTheSecurityHeaders(t *testing.T) {
	base, _, _ := runServer(t, nil)
	want := map[string]string{
		"Content-Security-Policy":    contentSecurityPolicy,
		"X-Content-Type-Options":     "nosniff",
		"X-Frame-Options":            "DENY",
		"Referrer-Policy":            "strict-origin-when-cross-origin",
		"Cross-Origin-Opener-Policy": "same-origin",
	}
	// The web UI, an API refusal, a probe and a refused Host.
	for _, tc := range []struct{ path, host string }{{"/", ""}, {"/api/v1/layouts", ""}, {"/readyz", ""}, {"/", "rebind.example.test"}} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, base+tc.path, nil)
		if tc.host != "" {
			req.Host = tc.host
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		for k, v := range want {
			if got := res.Header.Get(k); got != v {
				t.Errorf("%s (Host %q) %s = %q, want %q", tc.path, tc.host, k, got, v)
			}
		}
		if res.Header.Get("Permissions-Policy") == "" {
			t.Errorf("%s (Host %q) has no Permissions-Policy", tc.path, tc.host)
		}
	}
}
