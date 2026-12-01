package app_test

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// Closure checks of Phase 9.1 on a real PostgreSQL: refresh racing logout and password changes, and
// the no-store policy of every authentication response.

func (w *world) closeAllSessions(number string) {
	w.t.Helper()
	mustExecSQL(w.t, w.db, `UPDATE auth_sessions SET revoked_at = now(), revoked_reason = 'LOGOUT'
		WHERE revoked_at IS NULL AND user_id = (SELECT id FROM users WHERE institutional_number = '`+number+`')`)
}

// race runs a and b at the same instant and waits for both.
func race(a, b func()) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(2)
	done.Add(2)
	for _, f := range []func(){a, b} {
		go func(f func()) {
			defer done.Done()
			ready.Done()
			<-start
			f()
		}(f)
	}
	ready.Wait()
	close(start)
	done.Wait()
}

func TestPhase9RefreshAndLogoutRace(t *testing.T) {
	w := newWorld(t)
	num := "40000001"

	t.Run("simultaneous refresh and logout never leave a live session", func(t *testing.T) {
		refreshWon, logoutFirst := 0, 0
		for i := 0; i < 40; i++ {
			w.closeAllSessions(num)
			cookie := w.login(num).refreshCookie()
			var rf, lo resp
			// Stagger the logout (0 to 6 ms) so both orders happen: logout first and refresh first.
			delay := time.Duration(i%8) * 800 * time.Microsecond
			race(func() { rf = w.c.refresh(cookie) }, func() { time.Sleep(delay); lo = w.c.logout(cookie) })
			if lo.status != 204 {
				t.Fatalf("iteration %d: logout %d", i, lo.status)
			}
			if rf.status != 200 && rf.status != 401 {
				t.Fatalf("iteration %d: refresh %d %s", i, rf.status, rf.body)
			}
			if got := w.activeSessions(num); got != 0 {
				t.Fatalf("iteration %d: refresh=%d logout=%d left %d live session(s): a closed login was resurrected", i, rf.status, lo.status, got)
			}
			if rf.status == 200 {
				refreshWon++
				// The cookie the late refresh handed out must be dead.
				if again := w.c.refresh(rf.refreshCookie()); again.status != 401 {
					t.Fatalf("iteration %d: the successor of a closed session refreshed: %d", i, again.status)
				}
				if me := w.c.do("GET", "/api/auth/me", str2(rf.json(t), "access_token"), ""); me.status != 401 {
					t.Fatalf("iteration %d: the late access token still works: %d", i, me.status)
				}
			} else {
				logoutFirst++
			}
		}
		t.Logf("40 races: refresh won %d times, logout won %d times", refreshWon, logoutFirst)
		if refreshWon == 0 {
			t.Log("warning: the refresh-first order was never exercised on this run")
		}
	})

	t.Run("logout right after a rotation with the old and with the new cookie", func(t *testing.T) {
		w.closeAllSessions(num)
		first := w.login(num).refreshCookie()
		rot := w.c.refresh(first)
		// The second tab still holds the old cookie when the user clicks logout (inside the 10 s grace).
		if out := w.c.logout(first); out.status != 204 {
			t.Fatalf("logout with the old cookie: %d", out.status)
		}
		if w.activeSessions(num) != 0 {
			t.Fatal("logout with the pre-rotation cookie left the successor alive")
		}
		if again := w.c.refresh(rot.refreshCookie()); again.status != 401 {
			t.Fatalf("refresh with the successor after logout: %d", again.status)
		}

		w.closeAllSessions(num)
		first = w.login(num).refreshCookie()
		rot = w.c.refresh(first)
		if out := w.c.logout(rot.refreshCookie()); out.status != 204 || w.activeSessions(num) != 0 {
			t.Fatalf("logout with the new cookie: %d live=%d", out.status, w.activeSessions(num))
		}
	})

	t.Run("repeated logout and refresh after logout", func(t *testing.T) {
		w.closeAllSessions(num)
		cookie := w.login(num).refreshCookie()
		before := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action = 'identity.logout'`)
		for i := 0; i < 4; i++ {
			if out := w.c.logout(cookie); out.status != 204 {
				t.Fatalf("logout #%d: %d", i, out.status)
			}
			if rf := w.c.refresh(cookie); rf.status != 401 || rf.header.Get("Set-Cookie") != "" {
				t.Fatalf("refresh #%d after logout: %d", i, rf.status)
			}
		}
		if got := w.sqlInt(`SELECT count(*) FROM audit_logs WHERE action = 'identity.logout'`) - before; got != 1 {
			t.Fatalf("%d logout audit rows, want 1", got)
		}
		if w.activeSessions(num) != 0 {
			t.Fatal("a session is alive")
		}
	})

	t.Run("a logout of one device never closes another device, even raced", func(t *testing.T) {
		w.closeAllSessions(num)
		a, b := w.login(num).refreshCookie(), w.login(num)
		race(func() { w.c.refresh(a) }, func() { w.c.logout(a) })
		if me := w.c.do("GET", "/api/auth/me", str2(b.json(t), "access_token"), ""); me.status != 200 {
			t.Fatalf("the other device was closed: %d", me.status)
		}
		if w.activeSessions(num) != 1 {
			t.Fatalf("live sessions = %d, want only the other device", w.activeSessions(num))
		}
	})
}

func TestPhase9PasswordChangeAndRefreshRace(t *testing.T) {
	w := newWorld(t)
	num := "40000002"
	pass := acadPass
	for i := 0; i < 40; i++ {
		w.closeAllSessions(num)
		loginAs := func(p string) resp {
			return w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"`+num+`","password":"`+p+`"}`)
		}
		a, b := loginAs(pass), loginAs(pass)
		if a.status != 200 || b.status != 200 {
			t.Fatalf("iteration %d: login %d/%d", i, a.status, b.status)
		}
		next := "rotating-passphrase-" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "-0123"
		var change, rf resp
		race(
			func() {
				change = w.c.do("PATCH", "/api/auth/password", str2(a.json(t), "access_token"),
					`{"current_password":"`+pass+`","new_password":"`+next+`"}`)
			},
			func() { time.Sleep(time.Duration(i%8) * 500 * time.Microsecond); rf = w.c.refresh(b.refreshCookie()) },
		)
		if change.status != 204 {
			t.Fatalf("iteration %d: change %d %s", i, change.status, change.body)
		}
		pass = next
		// Whatever the order, device B (rotated or not) must not survive the password change.
		if got := w.activeSessions(num); got != 1 {
			t.Fatalf("iteration %d: refresh=%d left %d live sessions after a password change, want 1 (the one that changed it)", i, rf.status, got)
		}
		if rf.status == 200 {
			if again := w.c.refresh(rf.refreshCookie()); again.status != 401 {
				t.Fatalf("iteration %d: a session that outlived the change refreshed: %d", i, again.status)
			}
		}
		if me := w.c.do("GET", "/api/auth/me", str2(a.json(t), "access_token"), ""); me.status != 200 {
			t.Fatalf("iteration %d: the session that changed the password was closed: %d", i, me.status)
		}
	}
}

func TestPhase9AuthResponsesAreNeverCached(t *testing.T) {
	w := newWorld(t)
	good := w.login("40000001")
	cookie := good.refreshCookie()
	access := str2(good.json(t), "access_token")
	for name, r := range map[string]resp{
		"login 200":       good,
		"login 401":       w.c.do("POST", "/api/auth/login", "", `{"institutional_number":"40000001","password":"wrong-password-123"}`),
		"login 403 csrf":  w.c.do("POST", "/api/auth/login", "", `{}`, "X-Test-Raw", "1"),
		"refresh 200":     w.c.refresh(cookie),
		"refresh 401":     w.c.refresh("nope"),
		"me 200":          w.c.do("GET", "/api/auth/me", w.token["s2"], ""),
		"me 401":          w.c.do("GET", "/api/auth/me", access, ""), // its session was rotated by the refresh above
		"logout 204":      w.c.logout("anything"),
		"logout 403 csrf": w.c.do("POST", "/api/auth/logout", "", "", "X-Test-Raw", "1"),
		"preflight":       w.c.do("OPTIONS", "/api/auth/refresh", "", ""),
	} {
		if cc := r.header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", name, cc)
		}
		if r.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing nosniff", name)
		}
	}
}
