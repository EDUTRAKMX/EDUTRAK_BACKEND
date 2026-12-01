package httpx

import (
	"net/http"

	"github.com/edutrak/backend/internal/platform/apperr"
)

// The web client authenticates its refresh token with a cookie, which the browser attaches on its own.
// That makes login, refresh and logout targets for cross-site request forgery, so they are only served
// to requests that prove they come from the application's own pages:
//
//   - Origin must be present, appear exactly once and match (byte for byte) one of the configured
//     origins. A missing Origin, "null" (sandboxed iframes, file:, redirects across origins) and any
//     other value are refused; there is no prefix, suffix or wildcard matching.
//   - X-EduTrak-Client: web must be present. A page of another site cannot add a custom header to a
//     cross-origin request without a CORS preflight, and the preflight is only granted to the origins
//     in the CORS list. The header is NOT a secret and does not replace the Origin check.
//
// SameSite=Strict on the cookie is a third layer, never the only one.
const (
	WebClientHeader = "X-EduTrak-Client"
	WebClientValue  = "web"
)

var (
	errCSRFOrigin = apperr.New(apperr.KindForbidden, "csrf_origin_rejected", "request origin is not allowed")
	errCSRFHeader = apperr.New(apperr.KindForbidden, "csrf_header_required", "missing or invalid "+WebClientHeader+" header")
)

// RequireWebOrigin rejects, with 403 and before anything is read or changed, every request that does not
// satisfy the rules above. allowed must hold validated origins (see ValidateOrigin); with an empty list
// every request is refused.
func RequireWebOrigin(allowed []string, next http.Handler) http.Handler {
	set := make(map[string]struct{}, len(allowed))
	for _, o := range allowed {
		set[o] = struct{}{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origins := r.Header.Values("Origin")
		if len(origins) != 1 {
			Error(w, r, errCSRFOrigin)
			return
		}
		if _, ok := set[origins[0]]; !ok {
			Error(w, r, errCSRFOrigin)
			return
		}
		if v := r.Header.Values(WebClientHeader); len(v) != 1 || v[0] != WebClientValue {
			Error(w, r, errCSRFHeader)
			return
		}
		next.ServeHTTP(w, r)
	})
}
