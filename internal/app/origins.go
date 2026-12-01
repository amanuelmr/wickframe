// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
)

// viteDevPort is where make dev serves the UI, proxying the API to this server.
const viteDevPort = 5173

// allowedOrigins returns the browser origins that may open a WebSocket: the
// public URL's origin when one is set; otherwise, on loopback, the server's
// own origin under every loopback name and the Vite dev server's; otherwise
// the listen address.
func allowedOrigins(publicURL string, addr net.Addr) ([]string, error) {
	if publicURL != "" {
		u, err := url.Parse(publicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("public URL %q is not an http or https URL", publicURL)
		}
		return []string{u.Scheme + "://" + u.Host}, nil
	}
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return nil, fmt.Errorf("listening on %s, not TCP", addr)
	}
	if !tcp.IP.IsLoopback() {
		return []string{"http://" + addr.String()}, nil
	}
	var origins []string
	for _, port := range []int{tcp.Port, viteDevPort} {
		p := strconv.Itoa(port)
		origins = append(origins, "http://127.0.0.1:"+p, "http://localhost:"+p, "http://[::1]:"+p)
	}
	return origins, nil
}
