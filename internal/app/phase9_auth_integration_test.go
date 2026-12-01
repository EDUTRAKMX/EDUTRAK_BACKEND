package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/edutrak/backend/internal/platform/config"
)

// Phase 9.1: cookie-based authentication through the full HTTP stack on a real PostgreSQL. All accounts
// come from newWorld (fictitious); every login uses the allowed web origin and the CSRF header unless
// the test says otherwise.

func sha256hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (w *world) login(number string) resp {
	w.t.Helper()
	return w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"`+number+`","password":"`+acadPass+`"}`)
}

func (w *world) activeSessions(number string) int {
	return w.sqlInt(`SELECT count(*) FROM auth_sessions s JOIN users u ON u.id = s.user_id
		WHERE u.institutional_number = $1 AND s.revoked_at IS NULL`, number)
}

func (w *world) totalSessions(number string) int {
	return w.sqlInt(`SELECT count(*) FROM auth_sessions s JOIN users u ON u.id = s.user_id WHERE u.institutional_number = $1`, number)
}

func TestPhase9CookieLoginAndRotation(t *testing.T) {
	w := newWorld(t)

	t.Run("login sets a hardened cookie, hashes it at rest and never returns it in JSON", func(t *testing.T) {
		r := w.login("40000001")
		if r.status != 200 {
			t.Fatalf("login %d %s", r.status, r.body)
		}
		cookie := r.refreshCookie()
		if cookie == "" {
			t.Fatal("no refresh cookie")
		}
		raw := r.header.Get("Set-Cookie")
		for _, attr := range []string{"__Secure-edutrak_refresh=", "HttpOnly", "Secure", "SameSite=Strict", "Path=/api/auth", "Max-Age=359"} { // 1 h minus the request time
			if !strings.Contains(raw, attr) {
				t.Errorf("Set-Cookie %q lacks %q", raw, attr)
			}
		}
		if strings.Contains(strings.ToLower(raw), "domain=") {
			t.Errorf("cookie must be host-only: %q", raw)
		}
		if got := r.header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q", got)
		}
		m := r.json(t)
		for _, k := range []string{"refresh_token", "refresh_expires_at"} {
			if _, ok := m[k]; ok {
				t.Errorf("JSON still carries %s", k)
			}
		}
		if strings.Contains(r.body, cookie) {
			t.Fatal("refresh token found in the JSON body")
		}
		if _, ok := m["session_expires_at"]; !ok {
			t.Error("session_expires_at missing")
		}
		// At rest: only the SHA-256, never the token itself.
		if n := w.sqlInt(`SELECT count(*) FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(cookie)); n != 1 {
			t.Fatalf("hash of the cookie stored %d times, want 1", n)
		}
		if n := w.sqlInt(`SELECT count(*) FROM auth_sessions WHERE refresh_token_hash = $1`, cookie); n != 0 {
			t.Fatal("the raw refresh token is stored")
		}
		// Lifetimes: 1 h inactivity in the test configuration, 30 days absolute by default.
		hash := sha256hex(cookie)
		if got := w.sqlInt(`SELECT extract(epoch FROM expires_at - created_at)::int FROM auth_sessions WHERE refresh_token_hash = $1`, hash); got != 3600 {
			t.Errorf("inactivity window = %ds, want 3600", got)
		}
		if got := w.sqlInt(`SELECT extract(epoch FROM absolute_expires_at - created_at)::int FROM auth_sessions WHERE refresh_token_hash = $1`, hash); got != 30*24*3600 {
			t.Errorf("absolute lifetime = %ds, want %d", got, 30*24*3600)
		}
	})

	t.Run("refresh rotates the cookie, keeps the absolute limit and kills the old token", func(t *testing.T) {
		r := w.login("40000002")
		liveBefore := w.activeSessions("40000002")
		first := r.refreshCookie()
		oldAccess, _ := r.json(t)["access_token"].(string)
		abs1 := w.sqlString(`SELECT absolute_expires_at::text FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(first))

		rot := w.c.refresh(first)
		if rot.status != 200 {
			t.Fatalf("refresh %d %s", rot.status, rot.body)
		}
		second := rot.refreshCookie()
		if second == "" || second == first {
			t.Fatalf("cookie not rotated (%q)", second)
		}
		if strings.Contains(rot.body, second) || strings.Contains(rot.body, `"refresh_token"`) {
			t.Fatal("refresh token leaked into the refresh response")
		}
		if abs2 := w.sqlString(`SELECT absolute_expires_at::text FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(second)); abs2 != abs1 {
			t.Fatalf("absolute limit moved on refresh: %s -> %s", abs1, abs2)
		}
		if got := w.sqlString(`SELECT revoked_reason FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(first)); got != "ROTATED" {
			t.Fatalf("old session reason = %q", got)
		}
		if again := w.c.refresh(first); again.status != 401 {
			t.Fatalf("old cookie after rotation: %d, want 401", again.status)
		}
		if me := w.c.do("GET", "/api/auth/me", oldAccess, ""); me.status != 401 {
			t.Fatalf("access token of the rotated session: %d, want 401", me.status)
		}
		newAccess, _ := rot.json(t)["access_token"].(string)
		if me := w.c.do("GET", "/api/auth/me", newAccess, ""); me.status != 200 {
			t.Fatalf("new access token: %d", me.status)
		}
		if got := w.activeSessions("40000002"); got != liveBefore {
			t.Fatalf("live sessions after a rotation = %d, want %d (the old one is replaced, not added to)", got, liveBefore)
		}
	})

	t.Run("the refresh token is read only from the cookie", func(t *testing.T) {
		cookie := w.login("40000003").refreshCookie()
		for name, r := range map[string]resp{
			"body":         w.c.do("POST", "/api/auth/refresh", "", `{"refresh_token":"`+cookie+`"}`),
			"query":        w.c.do("POST", "/api/auth/refresh?refresh_token="+cookie, "", "", "Origin", testWebOrigin, "X-EduTrak-Client", "web"),
			"header":       w.c.do("POST", "/api/auth/refresh", "", "", "X-Refresh-Token", cookie),
			"bearer":       w.c.do("POST", "/api/auth/refresh", cookie, ""),
			"no cookie":    w.c.do("POST", "/api/auth/refresh", "", ""),
			"junk cookie":  w.c.refresh("not-a-real-token"),
			"empty cookie": w.c.refresh(""),
		} {
			if r.status != 401 {
				t.Errorf("%s: status %d, want 401", name, r.status)
			}
			if r.header.Get("Set-Cookie") != "" {
				t.Errorf("%s: a failed refresh must not touch the cookie, got %q", name, r.header.Get("Set-Cookie"))
			}
		}
		if w.c.refresh(cookie).status != 200 {
			t.Fatal("the real cookie must still work after the failed attempts")
		}
	})
}

func TestPhase9AbsoluteSessionLimit(t *testing.T) {
	w := newWorld(t)
	num := "40000001"

	t.Run("the refresh window is clipped to the absolute limit", func(t *testing.T) {
		r := w.login(num)
		cookie := r.refreshCookie()
		// 20 min of inactivity left but only 30 min of life: a refresh may not grant the usual 1 h.
		mustExecSQL(t, w.db, `UPDATE auth_sessions SET expires_at = now() + interval '20 minutes', absolute_expires_at = now() + interval '30 minutes'
			WHERE refresh_token_hash = '`+sha256hex(cookie)+`'`)
		rot := w.c.refresh(cookie)
		if rot.status != 200 {
			t.Fatalf("refresh %d %s", rot.status, rot.body)
		}
		next := rot.refreshCookie()
		var slack int
		slack = w.sqlInt(`SELECT extract(epoch FROM absolute_expires_at - expires_at)::int FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(next))
		if slack != 0 {
			t.Fatalf("new expires_at is %ds before the absolute limit, want 0 (clipped)", slack)
		}
		if got := w.sqlInt(`SELECT extract(epoch FROM expires_at - now())::int FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(next)); got > 1800 || got < 1700 {
			t.Fatalf("remaining life = %ds, want about 1800", got)
		}
		if !strings.Contains(rot.header.Get("Set-Cookie"), "Max-Age=17") && !strings.Contains(rot.header.Get("Set-Cookie"), "Max-Age=18") {
			t.Fatalf("the cookie must expire with the session (<=1800 s): %q", rot.header.Get("Set-Cookie"))
		}
	})

	t.Run("past the limit nothing works and it is not reuse detection", func(t *testing.T) {
		r := w.login(num)
		cookie := r.refreshCookie()
		access, _ := r.json(t)["access_token"].(string)
		other := w.login(num) // a second, healthy login of the same user
		before := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action = 'identity.refresh_reuse_detected'`)
		mustExecSQL(t, w.db, `UPDATE auth_sessions SET created_at = now() - interval '31 days', expires_at = now() - interval '2 seconds',
			absolute_expires_at = now() - interval '1 second' WHERE refresh_token_hash = '`+sha256hex(cookie)+`'`)
		if rf := w.c.refresh(cookie); rf.status != 401 {
			t.Fatalf("refresh past the limit: %d", rf.status)
		}
		if me := w.c.do("GET", "/api/auth/me", access, ""); me.status != 401 {
			t.Fatalf("access token past the limit: %d", me.status)
		}
		if got := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action = 'identity.refresh_reuse_detected'`); got != before {
			t.Fatal("an expired session was treated as a replay")
		}
		if rf := w.c.refresh(other.refreshCookie()); rf.status != 200 {
			t.Fatalf("the user's other login must be unaffected: %d", rf.status)
		}
	})

	t.Run("inactivity expiry still applies on its own", func(t *testing.T) {
		cookie := w.login(num).refreshCookie()
		mustExecSQL(t, w.db, `UPDATE auth_sessions SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 second'
			WHERE refresh_token_hash = '`+sha256hex(cookie)+`'`)
		if rf := w.c.refresh(cookie); rf.status != 401 {
			t.Fatalf("idle session refresh: %d", rf.status)
		}
	})
}

func TestPhase9ConcurrentRefreshProducesOneSuccessor(t *testing.T) {
	w := newWorld(t)
	num := "50000001"
	cookie := w.login(num).refreshCookie()
	baseline := w.totalSessions(num) // the world's own login plus this one

	const n = 12
	results := make([]resp, n)
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(n)
	done.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer done.Done()
			ready.Done()
			<-start
			results[i] = w.c.doFrom("192.0.2.10:4321", "POST", "/api/auth/refresh", "", "", cookieHeader(cookie)...)
		}(i)
	}
	ready.Wait()
	close(start)
	done.Wait()

	wins, losses := 0, 0
	var winner resp
	for _, r := range results {
		switch r.status {
		case 200:
			wins++
			winner = r
		case 401:
			losses++
			if r.header.Get("Set-Cookie") != "" {
				t.Errorf("a losing refresh must not touch the cookie: %q", r.header.Get("Set-Cookie"))
			}
		default:
			t.Errorf("unexpected status %d: %s", r.status, r.body)
		}
	}
	if wins != 1 || losses != n-1 {
		t.Fatalf("%d winners and %d losers among %d simultaneous refreshes, want exactly 1 winner", wins, losses, n)
	}
	if got := w.totalSessions(num); got != baseline+1 {
		t.Fatalf("sessions after the race = %d, want %d (a single successor)", got, baseline+1)
	}
	if got := w.sqlInt(`SELECT count(*) FROM auth_sessions s JOIN users u ON u.id = s.user_id
		WHERE u.institutional_number = $1 AND s.revoked_at IS NULL AND s.created_at > now() - interval '1 minute'`, num); got != 2 {
		// the world's own login (still live) + exactly one successor of this chain
		t.Fatalf("live sessions = %d, want 2", got)
	}
	if got := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action = 'identity.refresh_reuse_detected'`); got != 0 {
		t.Fatalf("a concurrent refresh must not look like theft (audit rows: %d)", got)
	}
	// Multiple tabs: the loser retries with the cookie the winner just set, and succeeds.
	retry := w.c.refresh(winner.refreshCookie())
	if retry.status != 200 {
		t.Fatalf("retry with the new cookie: %d %s", retry.status, retry.body)
	}
	// A lost response: the winner's response never arrived, the client repeats the OLD token inside the
	// grace period: plain 401, and the live successor survives.
	if again := w.c.refresh(cookie); again.status != 401 {
		t.Fatalf("old cookie again: %d", again.status)
	}
	if me := w.c.do("GET", "/api/auth/me", str2(retry.json(t), "access_token"), ""); me.status != 200 {
		t.Fatalf("the successor must survive a replay inside the grace window: %d", me.status)
	}
}

func str2(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func TestPhase9Logout(t *testing.T) {
	w := newWorld(t)
	num := "40000001"

	t.Run("by cookie alone, with an invalid Authorization header, and only that session", func(t *testing.T) {
		a, b := w.login(num), w.login(num)
		aCookie, bAccess := a.refreshCookie(), str2(b.json(t), "access_token")

		// An expired/garbage access token is irrelevant, and a valid token of another session must not
		// decide which session is closed.
		out := w.c.do("POST", "/api/auth/logout", bAccess, "", cookieHeader(aCookie)...)
		if out.status != 204 || out.body != "" {
			t.Fatalf("logout %d %q", out.status, out.body)
		}
		set := out.header.Get("Set-Cookie")
		for _, attr := range []string{"__Secure-edutrak_refresh=;", "Path=/api/auth", "Max-Age=0", "HttpOnly", "Secure", "SameSite=Strict"} {
			if !strings.Contains(set, attr) {
				t.Errorf("clearing cookie %q lacks %q", set, attr)
			}
		}
		if got := w.sqlString(`SELECT revoked_reason FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(aCookie)); got != "LOGOUT" {
			t.Fatalf("session A reason = %q", got)
		}
		if me := w.c.do("GET", "/api/auth/me", str2(a.json(t), "access_token"), ""); me.status != 401 {
			t.Fatalf("access token of the closed session: %d, want 401 immediately", me.status)
		}
		if me := w.c.do("GET", "/api/auth/me", bAccess, ""); me.status != 200 {
			t.Fatalf("the other device must stay signed in: %d", me.status)
		}
		if rf := w.c.refresh(aCookie); rf.status != 401 {
			t.Fatalf("refresh after logout: %d", rf.status)
		}
	})

	t.Run("repeat, unknown, missing and revoked cookies are all 204 without side effects", func(t *testing.T) {
		r := w.login(num)
		cookie := r.refreshCookie()
		audit := func() int { return w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action = 'identity.logout'`) }
		before := audit()
		sessionsBefore := w.activeSessions(num)
		for i := 0; i < 3; i++ {
			if out := w.c.logout(cookie); out.status != 204 {
				t.Fatalf("logout #%d: %d", i, out.status)
			}
		}
		if got := audit() - before; got != 1 {
			t.Fatalf("audited %d logouts, want 1", got)
		}
		for name, c := range map[string]string{"unknown": "no-such-token", "empty": ""} {
			out := w.c.logout(c)
			if out.status != 204 || !strings.Contains(out.header.Get("Set-Cookie"), "Max-Age=0") {
				t.Errorf("%s cookie: %d %q", name, out.status, out.header.Get("Set-Cookie"))
			}
		}
		if out := w.c.do("POST", "/api/auth/logout", "", ""); out.status != 204 {
			t.Fatalf("no cookie: %d", out.status)
		}
		if got := w.activeSessions(num); got != sessionsBefore-1 {
			t.Fatalf("live sessions = %d, want %d (only the one logged out)", got, sessionsBefore-1)
		}
		if got := audit() - before; got != 1 {
			t.Fatalf("garbage logouts wrote audit rows (%d)", got)
		}
	})

	t.Run("a stale rotated cookie cannot close the live successor", func(t *testing.T) {
		first := w.login(num).refreshCookie()
		rot := w.c.refresh(first)
		mustExecSQL(t, w.db, `UPDATE auth_sessions SET revoked_at = revoked_at - interval '1 hour' WHERE revoked_reason = 'ROTATED'`)
		if out := w.c.logout(first); out.status != 204 {
			t.Fatalf("logout with stale cookie: %d", out.status)
		}
		if me := w.c.do("GET", "/api/auth/me", str2(rot.json(t), "access_token"), ""); me.status != 200 {
			t.Fatalf("successor was closed by a stale cookie: %d", me.status)
		}
		if w.c.refresh(rot.refreshCookie()).status != 200 {
			t.Fatal("successor cookie must still refresh")
		}
	})

	t.Run("works for a deactivated account and while a password change is pending", func(t *testing.T) {
		cookie := w.login("40000002").refreshCookie()
		mustExecSQL(t, w.db, `UPDATE users SET is_active = false WHERE institutional_number = '40000002'`)
		if out := w.c.logout(cookie); out.status != 204 {
			t.Fatalf("logout of a disabled account: %d", out.status)
		}
		if got := w.sqlString(`SELECT revoked_reason FROM auth_sessions WHERE refresh_token_hash = $1`, sha256hex(cookie)); got != "LOGOUT" {
			t.Fatalf("reason = %q", got)
		}
		mustExecSQL(t, w.db, `UPDATE users SET must_change_password = true WHERE institutional_number = '40000003'`)
		pending := w.login("40000003").refreshCookie()
		if out := w.c.logout(pending); out.status != 204 {
			t.Fatalf("logout while pending: %d", out.status)
		}
	})
}

func TestPhase9CSRFOverTheFullStack(t *testing.T) {
	w := newWorld(t)
	num := "40000001"
	good := w.login(num)
	cookie := good.refreshCookie()

	// Requests that are rejected must leave sessions exactly as they were.
	type attack struct {
		name string
		hdr  []string
	}
	attacks := []attack{
		{"no Origin", []string{"X-Test-Raw", "1", httpxClient(), "web"}},
		{"Origin null", []string{"X-Test-Raw", "1", "Origin", "null", httpxClient(), "web"}},
		{"foreign Origin", []string{"X-Test-Raw", "1", "Origin", "https://evil.example.com", httpxClient(), "web"}},
		{"lookalike Origin", []string{"X-Test-Raw", "1", "Origin", testWebOrigin + ".evil.com", httpxClient(), "web"}},
		{"no custom header", []string{"X-Test-Raw", "1", "Origin", testWebOrigin}},
		{"wrong custom header", []string{"X-Test-Raw", "1", "Origin", testWebOrigin, httpxClient(), "mobile"}},
	}
	for _, at := range attacks {
		for _, ep := range []struct{ path, body string }{
			{"/api/auth/login", `{"institutional_number":"` + num + `","password":"` + acadPass + `"}`},
			{"/api/auth/refresh", ""},
			{"/api/auth/logout", ""},
		} {
			t.Run(at.name+" "+ep.path, func(t *testing.T) {
				total, live := w.totalSessions(num), w.activeSessions(num)
				hdr := append(append([]string{}, at.hdr...), cookieHeader(cookie)...)
				r := w.c.do("POST", ep.path, "", ep.body, hdr...)
				if r.status != 403 {
					t.Fatalf("status %d, want 403: %s", r.status, r.body)
				}
				if c := r.errCode(t); c != "csrf_origin_rejected" && c != "csrf_header_required" {
					t.Fatalf("code %q", c)
				}
				if r.header.Get("Set-Cookie") != "" {
					t.Fatalf("a rejected request touched the cookie: %q", r.header.Get("Set-Cookie"))
				}
				if w.totalSessions(num) != total || w.activeSessions(num) != live {
					t.Fatal("a rejected request changed sessions")
				}
			})
		}
	}
	// After all the attacks the legitimate cookie is intact and still rotates.
	if rf := w.c.refresh(cookie); rf.status != 200 {
		t.Fatalf("legitimate refresh after the attacks: %d %s", rf.status, rf.body)
	}
}

func httpxClient() string { return "X-EduTrak-Client" }

func TestPhase9CORSAndCredentials(t *testing.T) {
	const (
		webOrigin = "https://app.example.edu"
		devOrigin = "http://localhost:4200"
		evil      = "https://evil.example.com"
	)
	w := newWorldWith(t, func(cfg *config.Config) {
		cfg.AuthAllowedOrigins = []string{webOrigin}
		cfg.CORSAllowedOrigins = []string{webOrigin, devOrigin}
	})
	preflight := func(origin, path string) resp {
		return w.c.do("OPTIONS", path, "", "", "Origin", origin, "Access-Control-Request-Method", "POST",
			"Access-Control-Request-Headers", "x-edutrak-client,content-type")
	}
	t.Run("the credentialed origin gets credentials and the custom header", func(t *testing.T) {
		for _, p := range []string{"/api/auth/login", "/api/auth/refresh", "/api/auth/logout"} {
			r := preflight(webOrigin, p)
			h := r.header
			if r.status != 204 || h.Get("Access-Control-Allow-Origin") != webOrigin || h.Get("Access-Control-Allow-Credentials") != "true" ||
				!strings.Contains(h.Get("Access-Control-Allow-Headers"), "X-EduTrak-Client") || !strings.Contains(h.Get("Access-Control-Allow-Methods"), "POST") {
				t.Fatalf("%s preflight = %d %v", p, r.status, h)
			}
		}
	})
	t.Run("an origin that is only CORS-allowed gets no credentials and cannot use the cookie endpoints", func(t *testing.T) {
		r := preflight(devOrigin, "/api/auth/refresh")
		if r.header.Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("credentials granted to %s: %v", devOrigin, r.header)
		}
		login := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000001","password":"`+acadPass+`"}`,
			"X-Test-Raw", "1", "Origin", devOrigin, "X-EduTrak-Client", "web")
		if login.status != 403 || login.errCode(t) != "csrf_origin_rejected" {
			t.Fatalf("login from the non-auth origin: %d %s", login.status, login.body)
		}
	})
	t.Run("an arbitrary origin is refused everywhere and never reflected", func(t *testing.T) {
		r := preflight(evil, "/api/auth/login")
		if r.status != 403 || r.header.Get("Access-Control-Allow-Origin") != "" || r.header.Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("hostile preflight = %d %v", r.status, r.header)
		}
		post := w.c.do("POST", "/api/auth/refresh", "", "", "X-Test-Raw", "1", "Origin", evil, "X-EduTrak-Client", "web")
		if post.status != 403 || post.header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("hostile POST = %d %v", post.status, post.header)
		}
	})
	t.Run("a credentialed response from the allowed origin echoes that exact origin", func(t *testing.T) {
		r := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000002","password":"`+acadPass+`"}`)
		if r.header.Get("Access-Control-Allow-Origin") != webOrigin || r.header.Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatalf("headers = %v", r.header)
		}
		if got := r.header.Get("Access-Control-Allow-Origin"); got == "*" {
			t.Fatal("wildcard with credentials")
		}
	})
}

func TestPhase9AccountStateRolesAndPasswordChange(t *testing.T) {
	w := newWorld(t)

	t.Run("a disabled account loses refresh, access and login at once", func(t *testing.T) {
		r := w.login("40000004")
		cookie, access := r.refreshCookie(), str2(r.json(t), "access_token")
		mustExecSQL(t, w.db, `UPDATE users SET is_active = false WHERE institutional_number = '40000004'`)
		if rf := w.c.refresh(cookie); rf.status != 401 {
			t.Fatalf("refresh of a disabled account: %d", rf.status)
		}
		if me := w.c.do("GET", "/api/auth/me", access, ""); me.status != 401 {
			t.Fatalf("access of a disabled account: %d", me.status)
		}
		if lg := w.login("40000004"); lg.status != 403 || lg.errCode(t) != "account_inactive" || lg.header.Get("Set-Cookie") != "" {
			t.Fatalf("login of a disabled account: %d %q", lg.status, lg.header.Get("Set-Cookie"))
		}
	})

	t.Run("roles are re-read on refresh, including users with several roles", func(t *testing.T) {
		cookie := w.login("40000003").refreshCookie()
		mustExecSQL(t, w.db, `INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r
			WHERE u.institutional_number = '40000003' AND r.code = 'TEACHER'`)
		rot := w.c.refresh(cookie)
		if rot.status != 200 {
			t.Fatalf("refresh %d", rot.status)
		}
		roles, _ := rot.json(t)["user"].(map[string]any)["roles"].([]any)
		if len(roles) != 2 {
			t.Fatalf("roles after refresh = %v, want STUDENT and TEACHER", roles)
		}
		access := str2(rot.json(t), "access_token")
		if r := w.c.do("GET", "/api/academic/terms/relevant", access, ""); r.status != 200 {
			t.Fatalf("multi-role user on a shared endpoint: %d", r.status)
		}
		mustExecSQL(t, w.db, `DELETE FROM user_roles WHERE user_id = (SELECT id FROM users WHERE institutional_number = '40000003') AND role_id = (SELECT id FROM roles WHERE code = 'TEACHER')`)
		again := w.c.refresh(rot.refreshCookie())
		if roles, _ := again.json(t)["user"].(map[string]any)["roles"].([]any); len(roles) != 1 {
			t.Fatalf("revoked role still returned: %v", roles)
		}
	})

	t.Run("refresh cannot skip a mandatory password change", func(t *testing.T) {
		adminAccess := w.token["admin"]
		before := w.login("40000002")
		var id string
		if err := w.db.Q(t.Context()).QueryRow(t.Context(), `SELECT id::text FROM users WHERE institutional_number = '40000002'`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if r := w.c.do("PUT", "/api/admin/users/"+id+"/password", adminAccess, `{"temporary_password":"temporary-passphrase-123"}`); r.status != 204 {
			t.Fatalf("reset %d", r.status)
		}
		if rf := w.c.refresh(before.refreshCookie()); rf.status != 401 {
			t.Fatalf("session from before the reset: %d, want 401", rf.status)
		}
		tmp := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000002","password":"temporary-passphrase-123"}`)
		if tmp.status != 200 {
			t.Fatalf("temp login %d", tmp.status)
		}
		rot := w.c.refresh(tmp.refreshCookie())
		if rot.status != 200 || rot.json(t)["user"].(map[string]any)["must_change_password"] != true {
			t.Fatalf("refresh lost the pending change: %d %s", rot.status, rot.body)
		}
		access := str2(rot.json(t), "access_token")
		if r := w.c.do("GET", "/api/academic/terms/relevant", access, ""); r.status != 403 || r.errCode(t) != "password_change_required" {
			t.Fatalf("gated endpoint after refresh: %d %s", r.status, r.body)
		}
		// Change it from the refreshed session; the other session of the account dies, this one lives.
		other := w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000002","password":"temporary-passphrase-123"}`)
		if r := w.c.do("PATCH", "/api/auth/password", access, `{"current_password":"temporary-passphrase-123","new_password":"brand-new-passphrase-123"}`); r.status != 204 {
			t.Fatalf("change %d %s", r.status, r.body)
		}
		if rf := w.c.refresh(other.refreshCookie()); rf.status != 401 {
			t.Fatalf("other session after the change: %d, want 401", rf.status)
		}
		ok := w.c.refresh(rot.refreshCookie())
		if ok.status != 200 || ok.json(t)["user"].(map[string]any)["must_change_password"] != false {
			t.Fatalf("the session that changed the password must keep refreshing: %d %s", ok.status, ok.body)
		}
		if r := w.c.do("GET", "/api/academic/terms/relevant", str2(ok.json(t), "access_token"), ""); r.status != 200 {
			t.Fatalf("after the change the account is fully usable: %d", r.status)
		}
	})
}

// A refreshed access token must grant exactly what a login token does: the authentication change cannot
// widen or narrow any permission of the existing modules (Phase 8 endpoints included).
func TestPhase9AuthorizationIsUnchangedForRefreshedTokens(t *testing.T) {
	w := newWorld(t)
	type probe struct{ method, path string }
	directory := probe{"GET", "/api/users"}
	relevant := probe{"GET", "/api/academic/terms/relevant"}
	createUser := probe{"POST", "/api/admin/users"}
	cases := []struct {
		who, number         string
		dir, rel, createAcc int
	}{
		{"admin", "10000001", 403, 403, 422},
		{"director", "20000001", 200, 200, 403},
		{"teacher", "30000001", 403, 200, 403},
		{"tutor", "50000001", 403, 200, 403},
		{"s1", "40000001", 403, 200, 403},
	}
	for _, c := range cases {
		t.Run(c.who, func(t *testing.T) {
			rot := w.c.refresh(w.login(c.number).refreshCookie())
			if rot.status != 200 {
				t.Fatalf("refresh %d", rot.status)
			}
			tok := str2(rot.json(t), "access_token")
			for _, p := range []struct {
				pr   probe
				want int
			}{{directory, c.dir}, {relevant, c.rel}, {createUser, c.createAcc}} {
				body := ""
				if p.pr.method == "POST" {
					body = `{}`
				}
				if got := w.c.do(p.pr.method, p.pr.path, tok, body).status; got != p.want {
					t.Errorf("%s %s as %s: %d, want %d", p.pr.method, p.pr.path, c.who, got, p.want)
				}
			}
			// The cookie alone never authorizes anything.
			if r := w.c.do("GET", "/api/users", "", "", cookieHeader(rot.refreshCookie())...); r.status != 401 {
				t.Errorf("cookie as credential on a Bearer endpoint: %d, want 401", r.status)
			}
			// A logged-out session loses everything at once.
			w.c.logout(rot.refreshCookie())
			if got := w.c.do("GET", "/api/academic/terms/relevant", tok, "").status; got != 401 {
				t.Errorf("after logout: %d, want 401", got)
			}
		})
	}
	_ = http.StatusOK
}
