// SPDX-License-Identifier: AGPL-3.0-only

// Package httpx makes outbound HTTP requests to user-supplied URLs (webhooks,
// ntfy, OIDC discovery) without letting them reach internal services.
//
// The address check runs in net.Dialer.Control, i.e. AFTER DNS resolution and
// on EVERY connection attempt (each resolved IP, each redirect hop, each
// reconnect). Checking the hostname's IPs before calling http.Get is not
// enough: a DNS-rebinding server can answer the check with a public IP and
// the real dial with 127.0.0.1.
package httpx

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// Mode selects how strict the block-list is.
type Mode int

const (
	// ModeServer blocks every non-public destination.
	ModeServer Mode = iota
	// ModePersonal allows private LAN ranges (a local user targeting their own
	// LAN ntfy server is legitimate) but still blocks cloud metadata, loopback
	// and link-local unless allow-listed.
	ModePersonal
)

// ErrBlocked is returned (wrapped) when a destination address is not allowed.
var ErrBlocked = errors.New("httpx: destination address blocked")

// Policy decides which resolved addresses may be dialed.
type Policy struct {
	Mode Mode
	// Allow lists operator-approved prefixes (config notify.allowPrivateHosts).
	// Metadata endpoints stay blocked even if allow-listed.
	Allow []netip.Prefix
}

var (
	// Cloud metadata endpoints: always blocked, in every mode.
	metadata = []netip.Prefix{
		netip.MustParsePrefix("169.254.169.254/32"), // AWS, GCP, Azure, OpenStack, ...
		netip.MustParsePrefix("169.254.170.2/32"),   // AWS ECS task metadata
		netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud
		netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS IPv6 IMDS
	}
	// Private ranges relaxed in personal mode.
	privateRanges = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"), // CGNAT, also Tailscale
		netip.MustParsePrefix("fc00::/7"),      // unique local
	}
	// Other non-public ranges: blocked in every mode unless allow-listed.
	reserved = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
	sixTo = netip.MustParsePrefix("2002::/16")
)

// Check reports whether addr may be dialed under p.
func (p Policy) Check(addr netip.Addr) error {
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid address", ErrBlocked)
	}
	addr = addr.Unmap() // ::ffff:127.0.0.1 is 127.0.0.1
	addr = addr.WithZone("")
	// IPv6 forms that embed an IPv4 address: judge the embedded address.
	if addr.Is6() {
		b := addr.As16()
		switch {
		case nat64.Contains(addr):
			return p.Check(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		case sixTo.Contains(addr):
			return p.Check(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
		}
	}
	for _, m := range metadata {
		if m.Contains(addr) {
			return fmt.Errorf("%w: %s is a cloud metadata endpoint", ErrBlocked, addr)
		}
	}
	for _, a := range p.Allow {
		if a.Contains(addr) {
			return nil
		}
	}
	switch {
	case addr.IsLoopback(), addr.IsLinkLocalUnicast(), addr.IsLinkLocalMulticast(),
		addr.IsInterfaceLocalMulticast(), addr.IsMulticast(), addr.IsUnspecified():
		return fmt.Errorf("%w: %s is not a public address", ErrBlocked, addr)
	}
	if addr == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return fmt.Errorf("%w: broadcast", ErrBlocked)
	}
	for _, r := range reserved {
		if r.Contains(addr) {
			return fmt.Errorf("%w: %s is reserved", ErrBlocked, addr)
		}
	}
	for _, r := range privateRanges {
		if r.Contains(addr) {
			if p.Mode == ModePersonal {
				return nil
			}
			return fmt.Errorf("%w: %s is private", ErrBlocked, addr)
		}
	}
	return nil
}

// Control is a net.Dialer.Control function. address is the already-resolved
// "ip:port" the dialer is about to connect to.
func (p Policy) Control(network, address string, _ syscall.RawConn) error {
	switch network {
	case "tcp4", "tcp6":
	default:
		return fmt.Errorf("%w: network %q", ErrBlocked, network)
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	return p.Check(ap.Addr())
}

// ClientOptions configures NewClient; zero values take the defaults below.
type ClientOptions struct {
	ConnectTimeout time.Duration // default 5s
	TotalTimeout   time.Duration // default 15s
	MaxRedirects   int           // default 3
	AllowHTTP      bool          // default false: https only (per-channel opt-in)
	resolver       *net.Resolver // tests answer names with it
}

// NewClient returns an http.Client whose every connection goes through p.
func NewClient(p Policy, o ClientOptions) *http.Client {
	if o.ConnectTimeout == 0 {
		o.ConnectTimeout = 5 * time.Second
	}
	if o.TotalTimeout == 0 {
		o.TotalTimeout = 15 * time.Second
	}
	if o.MaxRedirects == 0 {
		o.MaxRedirects = 3
	}
	dialer := &net.Dialer{Timeout: o.ConnectTimeout, Control: p.Control, Resolver: o.resolver}
	tr := &http.Transport{
		// Proxy MUST be nil: with a proxy, the dialer only sees the proxy's
		// address and the destination check is silently bypassed.
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   o.ConnectTimeout,
		ResponseHeaderTimeout: o.TotalTimeout,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{
		Timeout:   o.TotalTimeout,
		Transport: schemeGuard{next: tr, allowHTTP: o.AllowHTTP},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > o.MaxRedirects {
				return fmt.Errorf("httpx: more than %d redirects", o.MaxRedirects)
			}
			if req.URL.Host != via[0].URL.Host {
				return fmt.Errorf("%w: cross-host redirect to %s", ErrBlocked, req.URL.Host)
			}
			return nil // the new hop is dialed through Control again
		},
	}
}

// schemeGuard rejects non-https requests (including redirect hops) unless allowed.
type schemeGuard struct {
	next      http.RoundTripper
	allowHTTP bool
}

func (g schemeGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.URL.Scheme {
	case "https":
	case "http":
		if !g.allowHTTP {
			return nil, fmt.Errorf("%w: plain http not enabled for this channel", ErrBlocked)
		}
	default:
		return nil, fmt.Errorf("%w: scheme %q", ErrBlocked, req.URL.Scheme)
	}
	return g.next.RoundTrip(req)
}

// ErrBodyTooLarge is returned by ReadLimited when the body exceeds the cap.
var ErrBodyTooLarge = errors.New("httpx: response body too large")

// ReadLimited reads at most limit bytes (64 KiB for notification responses)
// and reports ErrBodyTooLarge instead of silently truncating.
func ReadLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return b[:limit], ErrBodyTooLarge
	}
	return b, nil
}

// Response is what Do read of a response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do sends req, always closes the body, and returns at most limit bytes of it.
func Do(c *http.Client, req *http.Request, limit int64) (Response, error) {
	resp, err := c.Do(req) //nolint:gosec // G704: the client's dialer checks every address (Policy.Control)
	if err != nil {
		return Response{}, err //nolint:wrapcheck // the client's own errors, ErrBlocked among them
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := ReadLimited(resp.Body, limit)
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, err
}
