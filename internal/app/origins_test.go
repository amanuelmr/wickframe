// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"net"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestAllowedOrigins(t *testing.T) {
	loopback := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 7317}
	for _, tt := range []struct {
		name      string
		publicURL string
		addr      net.Addr
		want      []string
	}{
		{"public URL", "https://charts.example.com/app", loopback, []string{"https://charts.example.com"}},
		{"public URL with a port", "http://10.0.0.5:8080", loopback, []string{"http://10.0.0.5:8080"}},
		{"public URL with case and a default port", "HTTPS://Charts.Example.COM:443/", loopback, []string{"https://charts.example.com"}},
		{"loopback", "", loopback, []string{
			"http://127.0.0.1:7317", "http://localhost:7317", "http://[::1]:7317",
			"http://127.0.0.1:5173", "http://localhost:5173", "http://[::1]:5173",
		}},
		{"another address", "", &net.TCPAddr{IP: net.IPv4(192, 168, 1, 20), Port: 7317}, []string{"http://192.168.1.20:7317"}},
	} {
		got, err := allowedOrigins(tt.publicURL, tt.addr)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("%s (-want +got):\n%s", tt.name, diff)
		}
	}
	for _, bad := range []string{"charts.example.com", "ftp://charts.example.com", "https://"} {
		if _, err := allowedOrigins(bad, loopback); err == nil {
			t.Errorf("allowedOrigins(%q) succeeded, want an error", bad)
		}
	}
}
