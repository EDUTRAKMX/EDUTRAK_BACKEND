package http

import (
	"net/http"
	"time"
)

// The refresh token reaches the browser only as this cookie. All of its attributes live here so that
// setting and clearing cannot drift apart (a cookie is only overwritten or deleted by a Set-Cookie with
// the same name, domain and path).
const (
	// SecureCookieName carries the __Secure- prefix: browsers refuse it unless it is set with Secure over
	// https. __Host- is not used because it requires Path=/, and the cookie is scoped to the auth routes.
	SecureCookieName = "__Secure-edutrak_refresh"
	// InsecureDevCookieName is only used by the explicit plain-http local development mode. A __Secure-
	// name cannot be set without Secure, hence the different name.
	InsecureDevCookieName = "edutrak_refresh"
	// CookiePath restricts the cookie to the authentication routes (login, refresh, logout, me, password);
	// it is never sent to the academic API. There is no Domain attribute, so it is host-only.
	CookiePath = "/api/auth"
)

// CookieConfig is the single description of the refresh cookie.
type CookieConfig struct {
	Name   string
	Secure bool
}

// NewCookieConfig returns the production-grade cookie unless insecureDev is set, which config.Load only
// permits when APP_ENV=development.
func NewCookieConfig(insecureDev bool) CookieConfig {
	if insecureDev {
		return CookieConfig{Name: InsecureDevCookieName, Secure: false}
	}
	return CookieConfig{Name: SecureCookieName, Secure: true}
}

// set sends the token, living until expires (the real end of the session, never beyond it).
func (c CookieConfig) set(w http.ResponseWriter, token string, expires, now time.Time) {
	maxAge := int(expires.Sub(now).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name: c.Name, Value: token, Path: CookiePath,
		Expires: expires.UTC().Truncate(time.Second), MaxAge: maxAge,
		HttpOnly: true, Secure: c.Secure, SameSite: http.SameSiteStrictMode,
	})
}

// clear deletes the cookie with the same name, path and flags it was created with.
func (c CookieConfig) clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: c.Name, Value: "", Path: CookiePath,
		Expires: time.Unix(0, 0).UTC(), MaxAge: -1,
		HttpOnly: true, Secure: c.Secure, SameSite: http.SameSiteStrictMode,
	})
}

// read returns the refresh token the browser sent, or "" when there is none OR when the request carries
// more than one cookie with that name. Duplicates happen when another application on the same host (or a
// sibling subdomain) plants a cookie of the same name; guessing which one is ours would let it choose, so
// refresh treats the situation as "no usable cookie" (401). The browser lists the cookie with the most
// specific path first, which is not something to rely on.
func (c CookieConfig) read(r *http.Request) string {
	var found []string
	for _, ck := range r.Cookies() {
		if ck.Name == c.Name {
			found = append(found, ck.Value)
		}
	}
	if len(found) != 1 {
		return ""
	}
	return found[0]
}

// readAll returns every non-empty value sent under the cookie name. Logout uses it so that a duplicate
// cannot stop a user from closing their session: each value is a secret that must match a live session to
// revoke anything, so processing all of them cannot revoke someone else's login.
func (c CookieConfig) readAll(r *http.Request) []string {
	var out []string
	for _, ck := range r.Cookies() {
		if ck.Name == c.Name && ck.Value != "" {
			out = append(out, ck.Value)
		}
	}
	return out
}
