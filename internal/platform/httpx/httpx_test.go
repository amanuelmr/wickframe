// SPDX-License-Identifier: AGPL-3.0-only

package httpx

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestPolicyCheck(t *testing.T) {
	t.Parallel()
	server := Policy{Mode: ModeServer}
	personal := Policy{Mode: ModePersonal}
	allowLoop := Policy{Mode: ModeServer, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("169.254.169.254/32")}}

	tests := []struct {
		addr          string
		server, perso bool // true = allowed
	}{
		{"93.184.216.34", true, true},
		{"2606:4700::1111", true, true},
		{"127.0.0.1", false, false},
		{"::1", false, false},
		{"::ffff:127.0.0.1", false, false}, // IPv4-mapped loopback
		{"0.0.0.0", false, false},
		{"::", false, false},
		{"169.254.169.254", false, false}, // metadata: never
		{"::ffff:169.254.169.254", false, false},
		{"fd00:ec2::254", false, false},
		{"169.254.1.1", false, false}, // link-local
		{"fe80::1", false, false},
		{"10.1.2.3", false, true},
		{"172.16.0.1", false, true},
		{"192.168.1.10", false, true},
		{"100.64.0.1", false, true}, // CGNAT
		{"fd12:3456::1", false, true},
		{"224.0.0.1", false, false},
		{"255.255.255.255", false, false},
		{"198.18.0.1", false, false},
		{"64:ff9b::7f00:1", false, false},  // NAT64 embedding 127.0.0.1
		{"64:ff9b::5db8:d822", true, true}, // NAT64 embedding 93.184.216.34
		{"2002:7f00:1::", false, false},    // 6to4 embedding 127.0.0.1
		{"2002:c0a8:10a::", false, true},   // 6to4 embedding 192.168.1.10
		{"::ffff:10.0.0.1", false, true},   // mapped private
	}
	for _, tc := range tests {
		a := netip.MustParseAddr(tc.addr)
		if got := server.Check(a) == nil; got != tc.server {
			t.Errorf("server %s allowed=%v want %v", tc.addr, got, tc.server)
		}
		if got := personal.Check(a) == nil; got != tc.perso {
			t.Errorf("personal %s allowed=%v want %v", tc.addr, got, tc.perso)
		}
	}
	if err := allowLoop.Check(netip.MustParseAddr("127.0.0.1")); err != nil {
		t.Errorf("allow-listed loopback blocked: %v", err)
	}
	if err := allowLoop.Check(netip.MustParseAddr("169.254.169.254")); err == nil {
		t.Error("metadata must stay blocked even when allow-listed")
	}
}

func TestClient_RefusesLoopbackInServerMode(t *testing.T) {
	t.Parallel()
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()

	c := NewClient(Policy{Mode: ModeServer}, ClientOptions{AllowHTTP: true})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader("{}"))
	_, err := Do(c, req, 64<<10)
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
	if hits != 0 {
		t.Fatal("request reached the server")
	}
}

// A name is checked by the address it resolves to on the dial itself, which
// is what defeats DNS rebinding: localhost passes any check of the URL.
func TestClient_ChecksTheAddressANameResolvesTo(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	u := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	if _, err := Do(NewClient(Policy{Mode: ModePersonal}, ClientOptions{AllowHTTP: true}), req, 1024); !errors.Is(err, ErrBlocked) {
		t.Fatalf("GET %s = %v, want ErrBlocked", u, err)
	}
}

func TestClient_AllowListAndLimits(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 100))) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", http.StatusFound) })
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:1/x", http.StatusFound) // different host string
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := Policy{Mode: ModeServer, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	c := NewClient(p, ClientOptions{AllowHTTP: true})
	get := func(path string, limit int64) ([]byte, error) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
		r, err := Do(c, req, limit)
		return r.Body, err
	}

	if b, err := get("/ok", 1024); err != nil || len(b) != 100 {
		t.Fatalf("allow-listed request: len=%d err=%v", len(b), err)
	}
	if _, err := get("/ok", 10); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("body cap: err=%v", err)
	}
	if _, err := get("/loop", 1024); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("redirect loop: err=%v", err)
	}
	if _, err := get("/away", 1024); !errors.Is(err, ErrBlocked) {
		t.Fatalf("cross-host redirect: err=%v", err)
	}

	httpsOnly := NewClient(p, ClientOptions{})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/ok", nil)
	if _, err := Do(httpsOnly, req, 1024); !errors.Is(err, ErrBlocked) {
		t.Fatalf("https-only: err=%v", err)
	}
}

// Server mode allows only public addresses and the allow-list; personal mode
// adds private LAN ranges; metadata is blocked in every mode.
func TestPolicyModeMatrix(t *testing.T) {
	t.Parallel()
	addrs := map[string]string{"public": "8.8.8.8", "lan": "192.168.1.5", "loopback": "127.0.0.1", "link-local": "169.254.1.1", "metadata": "169.254.169.254"}
	allowed := map[Mode]map[bool][]string{
		ModeServer:   {false: {"public"}, true: {"public", "lan", "loopback", "link-local"}},
		ModePersonal: {false: {"public", "lan"}, true: {"public", "lan", "loopback", "link-local"}},
	}
	for mode, byList := range allowed {
		for listed, want := range byList {
			p := Policy{Mode: mode}
			if listed {
				for _, a := range addrs {
					p.Allow = append(p.Allow, netip.PrefixFrom(netip.MustParseAddr(a), 32))
				}
			}
			for name, a := range addrs {
				ok := p.Check(netip.MustParseAddr(a)) == nil
				if ok != slices.Contains(want, name) {
					t.Errorf("mode %d, allow-listed %v: %s allowed %v", mode, listed, name, ok)
				}
			}
		}
	}
}

func TestClient_ARedirectToAPrivateHostIsRefusedInServerMode(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://10.0.0.1/admin", http.StatusFound)
	}))
	defer srv.Close()
	// The test server stands in for a public host.
	p := Policy{Mode: ModeServer, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader("{}"))
	if _, err := Do(NewClient(p, ClientOptions{AllowHTTP: true}), req, 1024); !errors.Is(err, ErrBlocked) {
		t.Fatalf("redirect to 10.0.0.1 = %v, want ErrBlocked", err)
	}
}
