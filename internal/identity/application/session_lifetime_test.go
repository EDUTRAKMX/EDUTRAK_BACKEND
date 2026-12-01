package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

// newLoggedIn returns an environment with one active student that has just signed in.
func newLoggedIn(t *testing.T) (*env, *domain.User, *AuthResult) {
	t.Helper()
	e := newEnv(t)
	u := e.addUser("20240001", true, domain.RoleStudent)
	res, err := e.svc.Login(context.Background(), LoginInput{InstitutionalNumber: "20240001", Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}
	return e, u, res
}

func sessionOf(t *testing.T, e *env, access string) *domain.Session {
	t.Helper()
	claims, err := e.svc.Tokens.ParseAccessToken(access, e.clock.now)
	if err != nil {
		t.Fatal(err)
	}
	return e.sessions.byID[claims.SessionID]
}

func TestSessionLifetimes(t *testing.T) {
	ctx := context.Background()

	t.Run("login fixes the absolute limit and the inactivity window separately", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		s := sessionOf(t, e, res.AccessToken)
		if !s.AbsoluteExpiresAt.Equal(t0.Add(DefaultSessionAbsoluteTTL)) {
			t.Fatalf("absolute = %v, want %v", s.AbsoluteExpiresAt, t0.Add(DefaultSessionAbsoluteTTL))
		}
		if !s.ExpiresAt.Equal(t0.Add(24 * time.Hour)) { // env RefreshTTL
			t.Fatalf("inactivity expiry = %v", s.ExpiresAt)
		}
		if !res.SessionExpiresAt.Equal(s.AbsoluteExpiresAt) || !res.RefreshExpiresAt.Equal(s.ExpiresAt) {
			t.Fatalf("result does not mirror the session: %+v", res)
		}
		if !res.AccessExpiresAt.Equal(t0.Add(15 * time.Minute)) {
			t.Fatalf("access expiry = %v", res.AccessExpiresAt)
		}
	})

	t.Run("a refresh slides the inactivity window but never moves the absolute limit", func(t *testing.T) {
		e, _, first := newLoggedIn(t)
		origin := sessionOf(t, e, first.AccessToken).AbsoluteExpiresAt
		e.clock.now = t0.Add(10 * time.Hour)
		second, err := e.svc.Refresh(ctx, first.RefreshToken, "", "")
		if err != nil {
			t.Fatal(err)
		}
		s := sessionOf(t, e, second.AccessToken)
		if !s.AbsoluteExpiresAt.Equal(origin) || !second.SessionExpiresAt.Equal(origin) {
			t.Fatalf("absolute moved: %v -> %v", origin, s.AbsoluteExpiresAt)
		}
		if !s.ExpiresAt.Equal(e.clock.now.Add(24 * time.Hour)) {
			t.Fatalf("inactivity window not renewed: %v", s.ExpiresAt)
		}
	})

	t.Run("a login that keeps refreshing still ends at the absolute limit", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		limit := t0.Add(DefaultSessionAbsoluteTTL)
		// Refresh every 20 hours (always inside the 24 h inactivity window) until the limit.
		for i := 0; ; i++ {
			e.clock.now = e.clock.now.Add(20 * time.Hour)
			if !e.clock.now.Before(limit) {
				break
			}
			next, err := e.svc.Refresh(ctx, res.RefreshToken, "", "")
			if err != nil {
				t.Fatalf("refresh %d at %v: %v", i, e.clock.now, err)
			}
			if next.RefreshExpiresAt.After(limit) || !next.SessionExpiresAt.Equal(limit) {
				t.Fatalf("expiry %v / %v beyond the limit %v", next.RefreshExpiresAt, next.SessionExpiresAt, limit)
			}
			res = next
			e.clock.now = e.clock.now.Add(11 * time.Second) // stay clear of the reuse-grace window
		}
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("refresh past the absolute limit: err = %v", err)
		}
		if _, err := e.svc.Authenticate(ctx, res.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("access token must not outlive its session: %v", err)
		}
	})

	t.Run("near the limit the refresh window is clipped to it", func(t *testing.T) {
		e, _, first := newLoggedIn(t)
		limit := t0.Add(30 * time.Hour)
		sessionOf(t, e, first.AccessToken).AbsoluteExpiresAt = limit
		e.clock.now = t0.Add(20 * time.Hour) // now + 24 h would be t0+44h, past the limit
		next, err := e.svc.Refresh(ctx, first.RefreshToken, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !next.RefreshExpiresAt.Equal(limit) || !next.SessionExpiresAt.Equal(limit) {
			t.Fatalf("refresh expiry %v / session %v, want both %v", next.RefreshExpiresAt, next.SessionExpiresAt, limit)
		}
		if got := sessionOf(t, e, next.AccessToken).ExpiresAt; !got.Equal(limit) {
			t.Fatalf("stored expiry %v, want %v", got, limit)
		}
	})

	t.Run("expiry by inactivity is independent of the absolute limit", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		e.clock.now = t0.Add(24*time.Hour + time.Second)
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("idle session: err = %v", err)
		}
		if got := e.auditActions(); len(got) != 0 {
			t.Fatalf("an expired session is not a replay, audit = %v", got)
		}
	})

	t.Run("an expired absolute limit is a plain 401, not reuse detection", func(t *testing.T) {
		e, u, res := newLoggedIn(t)
		other, _ := e.svc.Login(ctx, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
		s := sessionOf(t, e, res.AccessToken)
		s.ExpiresAt = t0.Add(48 * time.Hour) // inactivity still open
		s.AbsoluteExpiresAt = t0.Add(time.Hour)
		e.clock.now = t0.Add(2 * time.Hour)
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("err = %v", err)
		}
		if _, err := e.svc.Authenticate(ctx, res.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatal("the access token of a session past its absolute limit must be refused")
		}
		if len(e.auditActions()) != 0 || e.sessions.activeSessions(u.ID) != 2 {
			t.Fatalf("no cascade expected: audit=%v active=%d", e.auditActions(), e.sessions.activeSessions(u.ID))
		}
		if _, err := e.svc.Refresh(ctx, other.RefreshToken, "", ""); err != nil {
			t.Fatalf("the other login is unaffected: %v", err)
		}
	})

	t.Run("a session created before the limit existed is never extended", func(t *testing.T) {
		// Migration 0013 gives old rows absolute_expires_at = expires_at.
		e, _, res := newLoggedIn(t)
		s := sessionOf(t, e, res.AccessToken)
		s.AbsoluteExpiresAt = s.ExpiresAt // t0 + 24h
		e.clock.now = t0.Add(12 * time.Hour)
		next, err := e.svc.Refresh(ctx, res.RefreshToken, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !next.RefreshExpiresAt.Equal(t0.Add(24*time.Hour)) || !next.SessionExpiresAt.Equal(t0.Add(24*time.Hour)) {
			t.Fatalf("legacy session was extended: refresh %v session %v", next.RefreshExpiresAt, next.SessionExpiresAt)
		}
		e.clock.now = t0.Add(24*time.Hour + time.Minute)
		if _, err := e.svc.Refresh(ctx, next.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("legacy chain must end at its original expiry: %v", err)
		}
	})

	t.Run("lifetimes are validated and defaulted", func(t *testing.T) {
		e := newEnv(t)
		if e.svc.SessionAbsoluteTTL != DefaultSessionAbsoluteTTL {
			t.Fatalf("default = %v", e.svc.SessionAbsoluteTTL)
		}
		d := e.svc.Deps
		d.SessionAbsoluteTTL = -time.Hour
		if _, err := NewService(d); err == nil {
			t.Fatal("negative absolute TTL must be rejected")
		}
		d = e.svc.Deps
		d.RefreshTTL = 0
		if _, err := NewService(d); err == nil {
			t.Fatal("zero refresh TTL must be rejected")
		}
	})
}

func TestRefreshChecksTheAccountEveryTime(t *testing.T) {
	ctx := context.Background()
	t.Run("deactivated user", func(t *testing.T) {
		e, u, res := newLoggedIn(t)
		e.users.byID[u.ID].IsActive = false
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("removed user", func(t *testing.T) {
		e, u, res := newLoggedIn(t)
		delete(e.users.byID, u.ID)
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("roles are not frozen into the session", func(t *testing.T) {
		e, u, res := newLoggedIn(t)
		e.users.byID[u.ID].Roles = []domain.Role{domain.RoleTeacher}
		next, err := e.svc.Refresh(ctx, res.RefreshToken, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(next.User.Roles) != 1 || next.User.Roles[0] != domain.RoleTeacher {
			t.Fatalf("refresh returned stale roles: %v", next.User.Roles)
		}
		p, err := e.svc.Authenticate(ctx, next.AccessToken)
		if err != nil || !p.HasRole(domain.RoleTeacher) || p.HasRole(domain.RoleStudent) {
			t.Fatalf("principal = %+v err=%v", p, err)
		}
	})
	t.Run("a pending password change survives refresh and keeps gating", func(t *testing.T) {
		e, u, res := newLoggedIn(t)
		e.users.byID[u.ID].MustChangePassword = true
		next, err := e.svc.Refresh(ctx, res.RefreshToken, "", "")
		if err != nil || !next.User.MustChangePassword {
			t.Fatalf("flag lost on refresh: %+v %v", next, err)
		}
		p, _ := e.svc.Authenticate(ctx, next.AccessToken)
		if !p.MustChangePassword {
			t.Fatal("principal must still carry the pending password change")
		}
	})
	t.Run("password change keeps the current session refreshable and kills the others", func(t *testing.T) {
		e, u, mine := newLoggedIn(t)
		other, _ := e.svc.Login(ctx, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
		p, _ := e.svc.Authenticate(ctx, mine.AccessToken)
		if err := e.svc.ChangePassword(ctx, p, goodPassword, "another-long-password"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Refresh(ctx, mine.RefreshToken, "", ""); err != nil {
			t.Fatalf("own session must keep working: %v", err)
		}
		if _, err := e.svc.Refresh(ctx, other.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("other session must be revoked: %v", err)
		}
	})
	t.Run("admin reset revokes every session, refresh included", func(t *testing.T) {
		e, u, res := newLoggedIn(t)
		admin := e.addUser("10000001", true, domain.RoleAdmin)
		adminP := domain.Principal{UserID: admin.ID, SessionID: uuid.New(), Roles: []domain.Role{domain.RoleAdmin}}
		if err := e.svc.ResetPassword(ctx, adminP, u.ID, "temporary-long-pass"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestLogoutByRefreshToken(t *testing.T) {
	ctx := context.Background()

	t.Run("works with an expired access token and kills the access token at once", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		e.clock.now = t0.Add(time.Hour) // access token (15 min) is long expired, session (24 h) still open
		if _, err := e.svc.Authenticate(ctx, res.AccessToken); err == nil {
			t.Fatal("precondition: access token should be expired")
		}
		if err := e.svc.Logout(ctx, res.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("refresh after logout: %v", err)
		}
		if got := e.auditActions(); len(got) != 1 || got[0] != "identity.logout" || e.audit.events[0].ActorUserID == nil {
			t.Fatalf("audit = %v", got)
		}
	})

	t.Run("a valid access token stops working immediately because its session is revoked", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		if _, err := e.svc.Authenticate(ctx, res.AccessToken); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Logout(ctx, res.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Authenticate(ctx, res.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("access token survived logout: %v", err)
		}
	})

	t.Run("empty, unknown, repeated and revoked tokens succeed silently without side effects", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		for _, tok := range []string{"", "made-up", "refresh-999"} {
			if err := e.svc.Logout(ctx, tok); err != nil {
				t.Fatalf("token %q: %v", tok, err)
			}
		}
		if len(e.auditActions()) != 0 || e.sessions.activeSessions(sessionOf(t, e, res.AccessToken).UserID) != 1 {
			t.Fatal("garbage tokens must not change anything")
		}
		if err := e.svc.Logout(ctx, res.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Logout(ctx, res.RefreshToken); err != nil {
			t.Fatalf("second logout: %v", err)
		}
		if got := e.auditActions(); len(got) != 1 {
			t.Fatalf("audit rows = %v, want exactly one", got)
		}
	})

	t.Run("only the session that owns the token is revoked", func(t *testing.T) {
		e, u, mine := newLoggedIn(t)
		other, _ := e.svc.Login(ctx, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
		stranger := e.addUser("20240002", true, domain.RoleStudent)
		theirs, _ := e.svc.Login(ctx, LoginInput{InstitutionalNumber: stranger.InstitutionalNumber, Password: goodPassword})
		if err := e.svc.Logout(ctx, mine.RefreshToken); err != nil {
			t.Fatal(err)
		}
		for name, tok := range map[string]string{"same user, other device": other.AccessToken, "another user": theirs.AccessToken} {
			if _, err := e.svc.Authenticate(ctx, tok); err != nil {
				t.Fatalf("%s must stay signed in: %v", name, err)
			}
		}
	})

	t.Run("a rotated or already revoked token never cascades", func(t *testing.T) {
		e, u, first := newLoggedIn(t)
		second, _ := e.svc.Refresh(ctx, first.RefreshToken, "", "")
		e.clock.now = e.clock.now.Add(time.Minute) // far beyond the grace period
		if err := e.svc.Logout(ctx, first.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Authenticate(ctx, second.AccessToken); err != nil {
			t.Fatalf("logout with a stale token must not end the live session: %v", err)
		}
		if e.sessions.activeSessions(u.ID) != 1 || len(e.auditActions()) != 0 {
			t.Fatalf("active=%d audit=%v", e.sessions.activeSessions(u.ID), e.auditActions())
		}
	})

	t.Run("sessions of a deactivated user or past their limit can still be closed", func(t *testing.T) {
		e, u, res := newLoggedIn(t)
		e.users.byID[u.ID].IsActive = false
		e.clock.now = t0.Add(48 * time.Hour) // inactivity expired as well
		if err := e.svc.Logout(ctx, res.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if s := sessionOf2(e, u.ID); s != nil && s.RevokedAt == nil {
			t.Fatal("the session should have been revoked")
		}
	})
}

func sessionOf2(e *env, uid uuid.UUID) *domain.Session {
	for _, s := range e.sessions.byID {
		if s.UserID == uid {
			return s
		}
	}
	return nil
}

// An access token is only a pointer to a session: Authenticate re-reads the session and the user on every
// request, so a JWT that is still inside its own 15 minutes stops working the instant its session ends
// for any reason. These tests pin the exact time boundaries and every revocation path.
func TestAccessTokenNeverOutlivesItsSession(t *testing.T) {
	ctx := context.Background()
	accepts := func(e *env, tok string) bool { _, err := e.svc.Authenticate(ctx, tok); return err == nil }

	t.Run("effective session expiry: valid one second before, refused at the instant", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		s := sessionOf(t, e, res.AccessToken)
		end := t0.Add(10 * time.Minute) // the JWT itself would be good until t0+15m
		s.ExpiresAt, s.AbsoluteExpiresAt = end, end
		e.clock.now = end.Add(-time.Second)
		if !accepts(e, res.AccessToken) {
			t.Fatal("one second before the end the session is still valid")
		}
		e.clock.now = end
		if accepts(e, res.AccessToken) {
			t.Fatal("the JWT is unexpired but its session ended: it must be refused")
		}
		e.clock.now = end.Add(time.Minute)
		if accepts(e, res.AccessToken) {
			t.Fatal("still refused afterwards")
		}
	})

	t.Run("absolute limit alone: refused at the limit even if the inactivity window is open", func(t *testing.T) {
		e, _, res := newLoggedIn(t)
		s := sessionOf(t, e, res.AccessToken)
		s.AbsoluteExpiresAt = t0.Add(5 * time.Minute) // ExpiresAt stays at t0+24h
		e.clock.now = t0.Add(5*time.Minute - time.Second)
		if !accepts(e, res.AccessToken) {
			t.Fatal("valid just before the absolute limit")
		}
		e.clock.now = t0.Add(5 * time.Minute)
		if accepts(e, res.AccessToken) {
			t.Fatal("absolute limit not enforced on protected requests")
		}
	})

	t.Run("a token issued right before the end of the session dies with the session", func(t *testing.T) {
		e, _, first := newLoggedIn(t)
		limit := t0.Add(30 * time.Hour)
		sessionOf(t, e, first.AccessToken).AbsoluteExpiresAt = limit
		e.clock.now = t0.Add(20 * time.Hour)
		mid, err := e.svc.Refresh(ctx, first.RefreshToken, "", "") // inherits the limit; window clipped to it
		if err != nil {
			t.Fatal(err)
		}
		e.clock.now = limit.Add(-2 * time.Minute)
		last, err := e.svc.Refresh(ctx, mid.RefreshToken, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !last.AccessExpiresAt.After(limit) {
			t.Fatalf("test premise: the JWT (%v) should outlive the session (%v)", last.AccessExpiresAt, limit)
		}
		e.clock.now = limit.Add(-time.Second)
		if !accepts(e, last.AccessToken) {
			t.Fatal("must still work before the limit")
		}
		e.clock.now = limit
		if accepts(e, last.AccessToken) {
			t.Fatalf("a JWT valid until %v authorized a request after the session limit %v", last.AccessExpiresAt, limit)
		}
	})

	t.Run("logout, rotation, password change, reset, reuse detection, deactivation and deletion", func(t *testing.T) {
		login := func() (*env, *domain.User, *AuthResult) { return newLoggedIn(t) }

		e, _, res := login()
		_ = e.svc.Logout(ctx, res.RefreshToken)
		if accepts(e, res.AccessToken) {
			t.Error("logout must end the access token immediately")
		}

		e, _, res = login()
		if _, err := e.svc.Refresh(ctx, res.RefreshToken, "", ""); err != nil {
			t.Fatal(err)
		}
		if accepts(e, res.AccessToken) {
			t.Error("the access token of a rotated session must stop working")
		}

		e, u, res := login()
		other, _ := e.svc.Login(ctx, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
		p, _ := e.svc.Authenticate(ctx, res.AccessToken)
		if err := e.svc.ChangePassword(ctx, p, goodPassword, "another-long-password"); err != nil {
			t.Fatal(err)
		}
		if accepts(e, other.AccessToken) || !accepts(e, res.AccessToken) {
			t.Error("password change: other sessions end, the current one continues")
		}

		e, u, res = login()
		admin := e.addUser("10000001", true, domain.RoleAdmin)
		ap := domain.Principal{UserID: admin.ID, Roles: []domain.Role{domain.RoleAdmin}}
		if err := e.svc.ResetPassword(ctx, ap, u.ID, "temporary-long-pass"); err != nil {
			t.Fatal(err)
		}
		if accepts(e, res.AccessToken) {
			t.Error("admin reset must end every session")
		}

		e, _, res = login()
		second, _ := e.svc.Refresh(ctx, res.RefreshToken, "", "")
		e.clock.now = e.clock.now.Add(11 * time.Second)
		_, _ = e.svc.Refresh(ctx, res.RefreshToken, "", "") // replay after the grace period
		if accepts(e, second.AccessToken) {
			t.Error("reuse detection must end the successor too")
		}

		e, u, res = login()
		e.users.byID[u.ID].IsActive = false
		if accepts(e, res.AccessToken) {
			t.Error("a deactivated user must lose the access token")
		}
		e, u, res = login()
		delete(e.users.byID, u.ID)
		if accepts(e, res.AccessToken) {
			t.Error("a deleted user must lose the access token")
		}
	})
}

// A logout that raced with a refresh (the same cookie sent twice, or a refresh answer still in flight) must
// leave nothing alive. Only the existing reuse grace is used; later or unrelated tokens change nothing.
func TestLogoutDuringARotationClosesTheSuccessor(t *testing.T) {
	ctx := context.Background()

	t.Run("old cookie within the grace period closes the session the refresh just created", func(t *testing.T) {
		e, u, first := newLoggedIn(t)
		second, err := e.svc.Refresh(ctx, first.RefreshToken, "", "")
		if err != nil {
			t.Fatal(err)
		}
		e.clock.now = e.clock.now.Add(3 * time.Second)
		if err := e.svc.Logout(ctx, first.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if e.sessions.activeSessions(u.ID) != 0 {
			t.Fatal("the successor stayed alive after the logout")
		}
		if _, err := e.svc.Authenticate(ctx, second.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("the successor's access token still works: %v", err)
		}
		if _, err := e.svc.Refresh(ctx, second.RefreshToken, "", ""); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("a closed session came back through refresh: %v", err)
		}
	})
	t.Run("only that rotation's successor: another device is untouched", func(t *testing.T) {
		e, u, first := newLoggedIn(t)
		e.clock.now = e.clock.now.Add(time.Second)
		other, _ := e.svc.Login(ctx, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
		e.clock.now = e.clock.now.Add(time.Second)
		if _, err := e.svc.Refresh(ctx, first.RefreshToken, "", ""); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Logout(ctx, first.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Authenticate(ctx, other.AccessToken); err != nil {
			t.Fatalf("another device was closed: %v", err)
		}
		if e.sessions.activeSessions(u.ID) != 1 {
			t.Fatalf("active = %d, want only the other device", e.sessions.activeSessions(u.ID))
		}
	})
	t.Run("beyond the grace period a stale cookie changes nothing", func(t *testing.T) {
		e, u, first := newLoggedIn(t)
		second, _ := e.svc.Refresh(ctx, first.RefreshToken, "", "")
		e.clock.now = e.clock.now.Add(DefaultReuseGrace + time.Second)
		if err := e.svc.Logout(ctx, first.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Authenticate(ctx, second.AccessToken); err != nil {
			t.Fatalf("a stale token ended a live session: %v", err)
		}
		if e.sessions.activeSessions(u.ID) != 1 || len(e.auditActions()) != 0 {
			t.Fatalf("active=%d audit=%v", e.sessions.activeSessions(u.ID), e.auditActions())
		}
	})
	t.Run("a session revoked for another reason is not a rotation", func(t *testing.T) {
		e, u, first := newLoggedIn(t)
		other, _ := e.svc.Login(ctx, LoginInput{InstitutionalNumber: u.InstitutionalNumber, Password: goodPassword})
		p, _ := e.svc.Authenticate(ctx, other.AccessToken)
		if err := e.svc.ChangePassword(ctx, p, goodPassword, "another-long-password"); err != nil { // revokes `first`
			t.Fatal(err)
		}
		if err := e.svc.Logout(ctx, first.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Authenticate(ctx, other.AccessToken); err != nil {
			t.Fatalf("the session that changed the password must survive: %v", err)
		}
	})
}
