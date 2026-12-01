// SPDX-License-Identifier: AGPL-3.0-only

package webaddr

import "testing"

func TestOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://charts.example.com":         "https://charts.example.com",
		"HTTPS://Charts.Example.COM:443":     "https://charts.example.com",
		"http://charts.example.com:80":       "http://charts.example.com",
		"http://charts.example.com:443":      "http://charts.example.com:443",
		"https://charts.example.com:80":      "https://charts.example.com:80",
		"http://127.0.0.1:7317":              "http://127.0.0.1:7317",
		"http://[::1]:7317":                  "http://[::1]:7317",
		"http://[::1]":                       "http://[::1]",
		"https://charts.example.com/app?x=1": "https://charts.example.com",
		"ftp://charts.example.com":           "",
		"charts.example.com":                 "",
		"null":                               "",
		"":                                   "",
	} {
		if got := Origin(in); got != want {
			t.Errorf("Origin(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHost(t *testing.T) {
	for in, want := range map[string]string{
		"charts.example.com":      "charts.example.com",
		"Charts.Example.COM:443":  "charts.example.com",
		"charts.example.com:80":   "charts.example.com",
		"charts.example.com:8443": "charts.example.com:8443",
		"127.0.0.1:7317":          "127.0.0.1:7317",
		"LOCALHOST:7317":          "localhost:7317",
		"[::1]:7317":              "[::1]:7317",
		"[::1]":                   "[::1]",
		"evil.example:7317":       "evil.example:7317",
	} {
		if got := Host(in); got != want {
			t.Errorf("Host(%q) = %q, want %q", in, got, want)
		}
	}
}
