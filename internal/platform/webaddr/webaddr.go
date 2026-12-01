// SPDX-License-Identifier: AGPL-3.0-only

// Package webaddr normalizes the origins and hosts that browsers send, so
// equal addresses compare equal.
package webaddr

import (
	"net"
	"net/url"
	"strings"
)

// Origin returns an origin such as "HTTPS://Charts.Example.com:443" as
// "https://charts.example.com": lowercase, without the scheme's default port.
// It returns "" for anything that is not an http or https origin.
func Origin(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	port := u.Port()
	if scheme == "http" && port == "80" || scheme == "https" && port == "443" {
		port = ""
	}
	return scheme + "://" + join(u.Hostname(), port)
}

// Host returns a Host header such as "Charts.Example.com:443" as
// "charts.example.com": lowercase, and without port 80 or 443, since the
// header does not say which scheme it came with.
func Host(host string) string {
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = strings.Trim(host, "[]"), ""
	}
	if port == "80" || port == "443" {
		port = ""
	}
	return join(name, port)
}

func join(name, port string) string {
	name = strings.ToLower(name)
	if port != "" {
		return net.JoinHostPort(name, port)
	}
	if strings.Contains(name, ":") {
		return "[" + name + "]"
	}
	return name
}
