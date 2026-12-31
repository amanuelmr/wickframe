// SPDX-License-Identifier: AGPL-3.0-only

package app

import "net/http"

// The policy of 10-frontend §8. The style hash admits the one stylesheet
// Lightweight Charts 5.3 inserts, for its attribution logo; a version that
// changes it fails the e2e CSP check.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; " +
	"style-src 'self' 'sha256-3pRED1tOXas1FXFoPb9TGCjmYe9XQsmO9OV23khV2nY='; " +
	"img-src 'self' data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'"

// securityHeaders sets the response headers of 11-security §6. TLS, and so
// Strict-Transport-Security, is the reverse proxy's.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), hid=(), bluetooth=(), display-capture=()")
		next.ServeHTTP(w, r)
	})
}
