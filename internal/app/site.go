// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"encoding/json/v2"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/amanuelmr/wickframe/internal/platform/webaddr"
)

// viteDevPort is where make dev serves the UI, proxying the API to this server.
const viteDevPort = 5173

// site holds the names browsers reach the server by.
type site struct {
	hosts   []string // the Host headers it answers, normalized
	origins []string // the origins that may open a WebSocket
}

// loopback refuses an address that is not loopback: until there is sign-in,
// anyone who can reach the server can use it (FR-USER-01, 11-security T1).
func loopback(key string, addr net.Addr) error {
	if tcp, ok := addr.(*net.TCPAddr); ok && tcp.IP.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%s is %s, which is not loopback: until Wickframe has sign-in it listens only on 127.0.0.1, ::1 or localhost, in personal and server mode; reach it from elsewhere through a reverse proxy on this host, with server.publicURL", key, addr)
}

// newSite works out the site from the public URL, or else from the loopback
// listen address.
func newSite(publicURL string, addr net.Addr) (site, error) {
	if publicURL != "" {
		origin := webaddr.Origin(publicURL)
		if origin == "" {
			return site{}, fmt.Errorf("server.publicURL %q is not an http or https URL", publicURL)
		}
		u, err := url.Parse(origin)
		if err != nil {
			return site{}, fmt.Errorf("server.publicURL %q: %w", publicURL, err)
		}
		return site{hosts: []string{webaddr.Host(u.Host)}, origins: []string{origin}}, nil
	}
	tcp, _ := addr.(*net.TCPAddr)
	var s site
	for _, port := range []int{tcp.Port, viteDevPort} {
		p := strconv.Itoa(port)
		for _, name := range []string{"127.0.0.1", "localhost", "[::1]"} {
			if port == tcp.Port {
				s.hosts = append(s.hosts, name+":"+p)
			}
			s.origins = append(s.origins, "http://"+name+":"+p)
		}
	}
	return s, nil
}

// check refuses a request whose Host is not one of the site's names with 421.
// A page that points its own domain at this address (DNS rebinding) then
// reaches nothing, though the browser treats it as same-origin.
func (s site) check(next http.Handler) http.Handler {
	refusal, _ := json.Marshal(map[string]any{
		"type": "urn:wickframe:problem:misdirected-request", "title": "Misdirected Request",
		"status": http.StatusMisdirectedRequest, "detail": "the Host header is not one of this server's names",
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(s.hosts, webaddr.Host(r.Host)) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusMisdirectedRequest)
			_, _ = w.Write(refusal)
			return
		}
		next.ServeHTTP(w, r)
	})
}
