package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/application"
	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/platform/httpx"
	"github.com/google/uuid"
)

const (
	fakeRefreshToken = "refresh-token-value-for-tests"
	loginBody        = `{"institutional_number":"20240001","password":"correct-horse-battery"}`
)

func authResult(refresh string, now time.Time) *application.AuthResult {
	return &application.AuthResult{
		AccessToken: "access.jwt.value", AccessExpiresAt: now.Add(15 * time.Minute),
		RefreshToken: refresh, RefreshExpiresAt: now.Add(7 * 24 * time.Hour),
		SessionExpiresAt: now.Add(30 * 24 * time.Hour),
		User: &domain.User{ID: uuid.New(), InstitutionalNumber: "20240001", Email: "20240001@uttcampus.edu.mx",
			FirstName: "Test", LastName: "User", Roles: []domain.Role{domain.RoleStudent}},
	}
}

var fixedNow = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func webServer(svc *stubService, web WebConfig) http.Handler {
	if web.AllowedOrigins == nil {
		web.AllowedOrigins = []string{testOrigin}
	}
	web.Now = func() time.Time { return fixedNow }
	return newServerWith(svc, web)
}

// rawRequest builds a request without the helper's automatic CSRF headers.
func rawRequest(method, path, body string, hdr map[string][]string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	return req
}

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func webHeaders(extra map[string][]string) map[string][]string {
	hdr := map[string][]string{"Origin": {testOrigin}, httpx.WebClientHeader: {httpx.WebClientValue}}
	for k, v := range extra {
		if v == nil {
			delete(hdr, k)
		} else {
			hdr[k] = v
		}
	}
	return hdr
}

func findCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestLoginSetsAnHttpOnlyCookieAndNeverReturnsTheRefreshToken(t *testing.T) {
	svc := &stubService{loginRes: authResult(fakeRefreshToken, fixedNow)}
	rec := serve(webServer(svc, WebConfig{}), rawRequest("POST", "/api/auth/login", loginBody, webHeaders(nil)))
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}

	c := findCookie(rec, SecureCookieName)
	if c == nil {
		t.Fatalf("no refresh cookie: %v", rec.Header()["Set-Cookie"])
	}
	if c.Value != fakeRefreshToken || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode ||
		c.Path != "/api/auth" || c.Domain != "" {
		t.Fatalf("cookie attributes wrong: %+v", c)
	}
	if want := int((7 * 24 * time.Hour).Seconds()); c.MaxAge != want {
		t.Fatalf("Max-Age = %d, want %d (the refresh expiry)", c.MaxAge, want)
	}
	if !c.Expires.Equal(fixedNow.Add(7 * 24 * time.Hour)) {
		t.Fatalf("Expires = %v", c.Expires)
	}
	if !strings.HasPrefix(c.Name, "__Secure-") {
		t.Fatal("secure cookie must carry the __Secure- prefix")
	}
	raw := rec.Header().Get("Set-Cookie")
	for _, attr := range []string{"HttpOnly", "Secure", "SameSite=Strict", "Path=/api/auth"} {
		if !strings.Contains(raw, attr) {
			t.Errorf("Set-Cookie %q lacks %s", raw, attr)
		}
	}
	if strings.Contains(strings.ToLower(raw), "domain=") {
		t.Errorf("cookie must be host-only: %q", raw)
	}

	// The JSON body: exactly these keys, and the refresh token appears nowhere in it.
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for k := range body {
		got[k] = true
	}
	want := []string{"token_type", "access_token", "access_expires_at", "session_expires_at", "user"}
	if len(got) != len(want) {
		t.Fatalf("body keys = %v, want %v", got, want)
	}
	for _, k := range want {
		if !got[k] {
			t.Fatalf("missing %q in %v", k, got)
		}
	}
	if strings.Contains(rec.Body.String(), fakeRefreshToken) || strings.Contains(strings.ToLower(rec.Body.String()), "refresh") {
		t.Fatalf("refresh token leaked into JSON: %s", rec.Body)
	}
}

func TestInsecureDevCookieIsAnExplicitDifferentConfiguration(t *testing.T) {
	svc := &stubService{loginRes: authResult(fakeRefreshToken, fixedNow)}
	rec := serve(webServer(svc, WebConfig{Cookie: NewCookieConfig(true)}), rawRequest("POST", "/api/auth/login", loginBody, webHeaders(nil)))
	c := findCookie(rec, InsecureDevCookieName)
	if c == nil || c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/api/auth" {
		t.Fatalf("dev cookie = %+v", c)
	}
	if findCookie(rec, SecureCookieName) != nil {
		t.Fatal("the secure name must not be used without Secure")
	}
	if sec := NewCookieConfig(false); sec.Name != SecureCookieName || !sec.Secure {
		t.Fatalf("default config must be the secure one: %+v", sec)
	}
	// Zero-value WebConfig is secure by default.
	h := NewHandler(svc, nil, WebConfig{})
	if h.web.Cookie.Name != SecureCookieName || !h.web.Cookie.Secure {
		t.Fatalf("zero WebConfig is not secure: %+v", h.web.Cookie)
	}
}

func TestFailedLoginSetsNoCookie(t *testing.T) {
	svc := &stubService{loginErr: domain.ErrInvalidCredentials}
	rec := serve(webServer(svc, WebConfig{}), rawRequest("POST", "/api/auth/login", loginBody, webHeaders(nil)))
	if rec.Code != 401 || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("status %d cookies %v", rec.Code, rec.Result().Cookies())
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("a failed login must not touch cookies")
	}
}

func TestLoginRequiresJSONContentType(t *testing.T) {
	svc := &stubService{loginRes: authResult(fakeRefreshToken, fixedNow)}
	rec := serve(webServer(svc, WebConfig{}), rawRequest("POST", "/api/auth/login", loginBody,
		webHeaders(map[string][]string{"Content-Type": {"text/plain"}})))
	if rec.Code != http.StatusUnsupportedMediaType || len(svc.called) != 0 {
		t.Fatalf("status %d called %v", rec.Code, svc.called)
	}
}

func TestRefreshReadsOnlyTheCookie(t *testing.T) {
	newTok := "rotated-refresh-token"
	t.Run("token comes from the cookie and the cookie is replaced", func(t *testing.T) {
		svc := &stubService{refreshRes: authResult(newTok, fixedNow)}
		req := rawRequest("POST", "/api/auth/refresh", "", webHeaders(nil))
		req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: fakeRefreshToken})
		rec := serve(webServer(svc, WebConfig{}), req)
		if rec.Code != 200 || svc.lastRefreshToken != fakeRefreshToken {
			t.Fatalf("status %d token %q", rec.Code, svc.lastRefreshToken)
		}
		c := findCookie(rec, SecureCookieName)
		if c == nil || c.Value != newTok || !c.HttpOnly || !c.Secure {
			t.Fatalf("cookie not rotated: %+v", c)
		}
		if strings.Contains(rec.Body.String(), newTok) || strings.Contains(rec.Body.String(), fakeRefreshToken) {
			t.Fatal("tokens leaked into JSON")
		}
	})
	t.Run("a token in the body, the query string or a header is ignored", func(t *testing.T) {
		svc := &stubService{}
		req := rawRequest("POST", "/api/auth/refresh?refresh_token=from-query",
			`{"refresh_token":"from-body"}`, webHeaders(map[string][]string{"X-Refresh-Token": {"from-header"}, "Authorization": {"Bearer from-bearer"}}))
		rec := serve(webServer(svc, WebConfig{}), req)
		if rec.Code != 401 {
			t.Fatalf("status %d", rec.Code)
		}
		if svc.lastRefreshToken != "" {
			t.Fatalf("service received %q; only the cookie may supply the token", svc.lastRefreshToken)
		}
	})
	t.Run("the dev cookie name is not honoured by a secure configuration", func(t *testing.T) {
		svc := &stubService{}
		req := rawRequest("POST", "/api/auth/refresh", "", webHeaders(nil))
		req.AddCookie(&http.Cookie{Name: InsecureDevCookieName, Value: fakeRefreshToken})
		serve(webServer(svc, WebConfig{}), req)
		if svc.lastRefreshToken != "" {
			t.Fatalf("service received %q", svc.lastRefreshToken)
		}
	})
	t.Run("a failed refresh neither sets nor clears the cookie", func(t *testing.T) {
		svc := &stubService{refreshErr: domain.ErrUnauthenticated}
		req := rawRequest("POST", "/api/auth/refresh", "", webHeaders(nil))
		req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: fakeRefreshToken})
		rec := serve(webServer(svc, WebConfig{}), req)
		if rec.Code != 401 || rec.Header().Get("Set-Cookie") != "" {
			t.Fatalf("status %d set-cookie %q", rec.Code, rec.Header().Get("Set-Cookie"))
		}
	})
}

func TestLogoutUsesTheCookieAndAlwaysClearsIt(t *testing.T) {
	assertCleared := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		c := findCookie(rec, SecureCookieName)
		if c == nil || c.Value != "" || c.MaxAge >= 0 {
			t.Fatalf("cookie not cleared: %+v (%v)", c, rec.Header()["Set-Cookie"])
		}
		// Same scope as when it was created, or the browser would keep the original.
		if c.Path != "/api/auth" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Domain != "" {
			t.Fatalf("clearing cookie has different attributes: %+v", c)
		}
	}
	t.Run("with the cookie and no Authorization header", func(t *testing.T) {
		svc := &stubService{}
		req := rawRequest("POST", "/api/auth/logout", "", webHeaders(nil))
		req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: fakeRefreshToken})
		rec := serve(webServer(svc, WebConfig{}), req)
		if rec.Code != 204 || svc.lastLogoutToken != fakeRefreshToken {
			t.Fatalf("status %d token %q", rec.Code, svc.lastLogoutToken)
		}
		assertCleared(t, rec)
	})
	t.Run("a bearer token does not choose the session", func(t *testing.T) {
		svc := &stubService{principals: map[string]domain.Principal{"tok": {UserID: uuid.New(), SessionID: uuid.New()}}}
		req := rawRequest("POST", "/api/auth/logout", "", webHeaders(map[string][]string{"Authorization": {"Bearer tok"}}))
		rec := serve(webServer(svc, WebConfig{}), req)
		if rec.Code != 204 || svc.lastLogoutToken != "" {
			t.Fatalf("status %d: logout acted on %q", rec.Code, svc.lastLogoutToken)
		}
		assertCleared(t, rec)
	})
	t.Run("without a cookie it is still 204 and idempotent", func(t *testing.T) {
		svc := &stubService{}
		for i := 0; i < 2; i++ {
			rec := serve(webServer(svc, WebConfig{}), rawRequest("POST", "/api/auth/logout", "", webHeaders(nil)))
			if rec.Code != 204 {
				t.Fatalf("call %d: status %d", i, rec.Code)
			}
			assertCleared(t, rec)
		}
	})
	t.Run("the dev configuration clears the dev cookie", func(t *testing.T) {
		svc := &stubService{}
		rec := serve(webServer(svc, WebConfig{Cookie: NewCookieConfig(true)}), rawRequest("POST", "/api/auth/logout", "", webHeaders(nil)))
		c := findCookie(rec, InsecureDevCookieName)
		if rec.Code != 204 || c == nil || c.MaxAge >= 0 || c.Secure {
			t.Fatalf("status %d cookie %+v", rec.Code, c)
		}
	})
}

// TestCSRFRejectionsHaveNoSideEffects walks the whole matrix on the three cookie endpoints.
func TestCSRFRejectionsHaveNoSideEffects(t *testing.T) {
	endpoints := []struct{ path, body string }{
		{"/api/auth/login", loginBody},
		{"/api/auth/refresh", ""},
		{"/api/auth/logout", ""},
	}
	cases := []struct {
		name string
		hdr  map[string][]string
		code string
	}{
		{"no Origin", webHeaders(map[string][]string{"Origin": nil}), "csrf_origin_rejected"},
		{"Origin null", webHeaders(map[string][]string{"Origin": {"null"}}), "csrf_origin_rejected"},
		{"empty Origin", webHeaders(map[string][]string{"Origin": {""}}), "csrf_origin_rejected"},
		{"foreign Origin", webHeaders(map[string][]string{"Origin": {"https://evil.example.com"}}), "csrf_origin_rejected"},
		{"suffix of the allowed host", webHeaders(map[string][]string{"Origin": {"https://app.example.edu.evil.com"}}), "csrf_origin_rejected"},
		{"prefix trick", webHeaders(map[string][]string{"Origin": {"https://evil.com/https://app.example.edu"}}), "csrf_origin_rejected"},
		{"subdomain", webHeaders(map[string][]string{"Origin": {"https://x.app.example.edu"}}), "csrf_origin_rejected"},
		{"other scheme", webHeaders(map[string][]string{"Origin": {"http://app.example.edu"}}), "csrf_origin_rejected"},
		{"other port", webHeaders(map[string][]string{"Origin": {"https://app.example.edu:8443"}}), "csrf_origin_rejected"},
		{"trailing slash", webHeaders(map[string][]string{"Origin": {testOrigin + "/"}}), "csrf_origin_rejected"},
		{"different case", webHeaders(map[string][]string{"Origin": {"https://APP.example.edu"}}), "csrf_origin_rejected"},
		{"two Origin headers", webHeaders(map[string][]string{"Origin": {testOrigin, "https://evil.example.com"}}), "csrf_origin_rejected"},
		{"Referer only", map[string][]string{httpx.WebClientHeader: {"web"}, "Referer": {testOrigin + "/login"}}, "csrf_origin_rejected"},
		{"custom header missing", webHeaders(map[string][]string{httpx.WebClientHeader: nil}), "csrf_header_required"},
		{"custom header wrong value", webHeaders(map[string][]string{httpx.WebClientHeader: {"mobile"}}), "csrf_header_required"},
		{"custom header different case value", webHeaders(map[string][]string{httpx.WebClientHeader: {"WEB"}}), "csrf_header_required"},
		{"custom header empty", webHeaders(map[string][]string{httpx.WebClientHeader: {""}}), "csrf_header_required"},
		{"custom header twice", webHeaders(map[string][]string{httpx.WebClientHeader: {"web", "web"}}), "csrf_header_required"},
	}
	for _, ep := range endpoints {
		for _, tc := range cases {
			t.Run(ep.path+" "+tc.name, func(t *testing.T) {
				svc := &stubService{loginRes: authResult(fakeRefreshToken, fixedNow), refreshRes: authResult(fakeRefreshToken, fixedNow)}
				req := rawRequest("POST", ep.path, ep.body, tc.hdr)
				req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: fakeRefreshToken})
				rec := serve(webServer(svc, WebConfig{}), req)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body)
				}
				var body struct{ Error struct{ Code string } }
				_ = json.Unmarshal(rec.Body.Bytes(), &body)
				if body.Error.Code != tc.code {
					t.Fatalf("code = %q, want %q", body.Error.Code, tc.code)
				}
				if len(svc.called) != 0 {
					t.Fatalf("a rejected request reached the use case: %v", svc.called)
				}
				if rec.Header().Get("Set-Cookie") != "" {
					t.Fatalf("a rejected request touched the cookie: %q", rec.Header().Get("Set-Cookie"))
				}
			})
		}
	}
}

func TestCSRFAcceptsEveryConfiguredOriginAndNothingElse(t *testing.T) {
	svc := &stubService{loginRes: authResult(fakeRefreshToken, fixedNow)}
	web := WebConfig{AllowedOrigins: []string{"https://app.example.edu", "http://localhost:4200"}}
	for _, origin := range []string{"https://app.example.edu", "http://localhost:4200"} {
		rec := serve(webServer(svc, web), rawRequest("POST", "/api/auth/login", loginBody, webHeaders(map[string][]string{"Origin": {origin}})))
		if rec.Code != 200 {
			t.Fatalf("%s: status %d", origin, rec.Code)
		}
	}
	rec := serve(webServer(svc, web), rawRequest("POST", "/api/auth/login", loginBody, webHeaders(map[string][]string{"Origin": {"http://localhost:5173"}})))
	if rec.Code != 403 {
		t.Fatalf("unlisted origin: status %d", rec.Code)
	}
}

func TestEmptyAllowListRefusesEverything(t *testing.T) {
	svc := &stubService{loginRes: authResult(fakeRefreshToken, fixedNow)}
	h := newServerWith(svc, WebConfig{}) // no AllowedOrigins
	for _, ep := range []string{"/api/auth/login", "/api/auth/refresh", "/api/auth/logout"} {
		rec := serve(h, rawRequest("POST", ep, loginBody, webHeaders(nil)))
		if rec.Code != 403 {
			t.Fatalf("%s: status %d, want 403", ep, rec.Code)
		}
	}
	if len(svc.called) != 0 {
		t.Fatalf("use cases called: %v", svc.called)
	}
}

func TestOtherAuthEndpointsStayBearerBased(t *testing.T) {
	// me and password never read the cookie and do not need the CSRF header: they are authorized by the
	// Authorization header, which a cross-site page cannot make the browser add.
	svc := &stubService{principals: map[string]domain.Principal{"good": {UserID: uuid.New(), Roles: []domain.Role{domain.RoleStudent}}}}
	h := webServer(svc, WebConfig{})
	req := rawRequest("GET", "/api/auth/me", "", map[string][]string{"Authorization": {"Bearer good"}})
	if rec := serve(h, req); rec.Code != 200 {
		t.Fatalf("me: %d", rec.Code)
	}
	req = rawRequest("GET", "/api/auth/me", "", nil)
	req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: "good"})
	if rec := serve(h, req); rec.Code != 401 {
		t.Fatalf("a cookie must not authenticate me: %d", rec.Code)
	}
}

// Two cookies with the refresh name can be sent when another application on the same host (or a sibling
// subdomain) plants one. The handler never guesses which is ours.
func TestDuplicateRefreshCookies(t *testing.T) {
	two := func(req *http.Request) *http.Request {
		req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: "planted-by-another-app"})
		req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: fakeRefreshToken})
		return req
	}
	t.Run("refresh treats an ambiguous cookie as no usable cookie", func(t *testing.T) {
		svc := &stubService{refreshRes: authResult("never-issued", fixedNow)}
		rec := serve(webServer(svc, WebConfig{}), two(rawRequest("POST", "/api/auth/refresh", "", webHeaders(nil))))
		if rec.Code != 200 && svc.lastRefreshToken != "" {
			t.Fatalf("the service must receive an empty token, got %q", svc.lastRefreshToken)
		}
		if svc.lastRefreshToken != "" {
			t.Fatalf("refresh used one of two ambiguous cookies: %q", svc.lastRefreshToken)
		}
	})
	t.Run("logout closes every session the cookies can prove they own, then clears the cookie", func(t *testing.T) {
		svc := &stubService{}
		rec := serve(webServer(svc, WebConfig{}), two(rawRequest("POST", "/api/auth/logout", "", webHeaders(nil))))
		if rec.Code != 204 || len(svc.logoutTokens) != 2 {
			t.Fatalf("status %d tokens %v", rec.Code, svc.logoutTokens)
		}
		if c := findCookie(rec, SecureCookieName); c == nil || c.MaxAge >= 0 {
			t.Fatalf("cookie not cleared: %+v", c)
		}
	})
	t.Run("a single cookie keeps working and a cookie with another name is ignored", func(t *testing.T) {
		svc := &stubService{}
		req := rawRequest("POST", "/api/auth/refresh", "", webHeaders(nil))
		req.AddCookie(&http.Cookie{Name: InsecureDevCookieName, Value: "x"})
		req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: fakeRefreshToken})
		serve(webServer(svc, WebConfig{}), req)
		if svc.lastRefreshToken != fakeRefreshToken {
			t.Fatalf("token = %q", svc.lastRefreshToken)
		}
	})
}
