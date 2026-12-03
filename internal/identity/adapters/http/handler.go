package http

import (
	"context"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/edutrak/backend/internal/identity/application"
	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/platform/apperr"
	"github.com/edutrak/backend/internal/platform/httpx"
	"github.com/edutrak/backend/internal/platform/netx"
	"github.com/google/uuid"
)

// Service is what the handlers need from the application layer.
type Service interface {
	Authenticator
	Login(ctx context.Context, in application.LoginInput) (*application.AuthResult, error)
	Refresh(ctx context.Context, refreshToken, userAgent, ip string) (*application.AuthResult, error)
	Logout(ctx context.Context, refreshToken string) error
	Me(ctx context.Context, p domain.Principal) (*domain.User, error)
	ChangePassword(ctx context.Context, p domain.Principal, current, next string) error
	ResetPassword(ctx context.Context, p domain.Principal, targetID uuid.UUID, temporary string) error
	CreateUser(ctx context.Context, p domain.Principal, in application.CreateUserInput) (*domain.User, error)
	ListDirectory(ctx context.Context, p domain.Principal, f domain.DirectoryFilter) ([]domain.DirectoryEntry, int, error)
	SecurityService
}

// WebConfig is the browser-facing part of the authentication transport.
type WebConfig struct {
	Cookie CookieConfig
	// AllowedOrigins is the CSRF allow-list for login, refresh and logout (exact origins). Empty refuses
	// every request to those three endpoints.
	AllowedOrigins []string
	// Now is the clock used for cookie lifetimes; nil means time.Now.
	Now func() time.Time
}

type Handler struct {
	svc            Service
	trustedProxies []netip.Prefix
	web            WebConfig
}

func NewHandler(svc Service, trustedProxies []netip.Prefix, web WebConfig) *Handler {
	if web.Now == nil {
		web.Now = time.Now
	}
	if web.Cookie.Name == "" {
		web.Cookie = NewCookieConfig(false)
	}
	return &Handler{svc: svc, trustedProxies: trustedProxies, web: web}
}

// csrf wraps the cookie-based endpoints. It runs before the handler, so a rejected request neither
// reads the body nor touches a session.
func (h *Handler) csrf(next http.HandlerFunc) http.Handler {
	return httpx.RequireWebOrigin(h.web.AllowedOrigins, next)
}

// Register mounts the identity routes on mux.
func (h *Handler) Register(mux *http.ServeMux) {
	// Cookie-based endpoints: CSRF-checked, and the refresh token is only ever read from / written to the
	// HttpOnly cookie. Logout does not need a Bearer token: the cookie identifies the session.
	mux.Handle("POST /api/auth/login", h.csrf(h.login))
	mux.Handle("POST /api/auth/refresh", h.csrf(h.refresh))
	mux.Handle("POST /api/auth/logout", h.csrf(h.logout))
	h.registerSecurity(mux)
	mux.Handle("GET /api/auth/me", AuthenticateAllowingPasswordChange(h.svc, http.HandlerFunc(h.me)))
	mux.Handle("PATCH /api/auth/password", AuthenticateAllowingPasswordChange(h.svc, http.HandlerFunc(h.changePassword)))

	// Academic directory (teachers, tutors, students): DIRECTOR only, decided by the use case.
	mux.Handle("GET /api/users", Authenticate(h.svc, http.HandlerFunc(h.listDirectory)))

	mux.Handle("POST /api/admin/users",
		Authenticate(h.svc, RequireRoles(http.HandlerFunc(h.createUser), domain.RoleAdmin)))
	mux.Handle("PUT /api/admin/users/{id}/password",
		Authenticate(h.svc, RequireRoles(http.HandlerFunc(h.resetPassword), domain.RoleAdmin)))
}

type userDTO struct {
	ID                  uuid.UUID     `json:"id"`
	InstitutionalNumber string        `json:"institutional_number"`
	Email               string        `json:"email"`
	FirstName           string        `json:"first_name"`
	LastName            string        `json:"last_name"`
	Roles               []domain.Role `json:"roles"`
	MustChangePassword  bool          `json:"must_change_password"`
}

func toUserDTO(u *domain.User) userDTO {
	roles := u.Roles
	if roles == nil {
		roles = []domain.Role{}
	}
	return userDTO{u.ID, u.InstitutionalNumber, u.Email, u.FirstName, u.LastName, roles, u.MustChangePassword}
}

// authDTO deliberately has no refresh token field: the web client receives it only as an HttpOnly cookie.
type authDTO struct {
	TokenType        string    `json:"token_type"`
	AccessToken      string    `json:"access_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	SessionExpiresAt time.Time `json:"session_expires_at"`
	User             userDTO   `json:"user"`
}

func toAuthDTO(r *application.AuthResult) authDTO {
	return authDTO{"Bearer", r.AccessToken, r.AccessExpiresAt, r.SessionExpiresAt, toUserDTO(r.User)}
}

// respondAuth sends the refresh cookie and then the JSON body (cookie first: headers must precede it).
func (h *Handler) respondAuth(w http.ResponseWriter, res *application.AuthResult) {
	h.web.Cookie.set(w, res.RefreshToken, res.RefreshExpiresAt, h.web.Now())
	httpx.JSON(w, http.StatusOK, toAuthDTO(res))
}

func (h *Handler) clientIP(r *http.Request) string {
	if ip, ok := netx.ClientIP(r, h.trustedProxies); ok {
		return ip.String()
	}
	return ""
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstitutionalNumber string `json:"institutional_number"`
		Password            string `json:"password"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	res, err := h.svc.Login(r.Context(), application.LoginInput{
		InstitutionalNumber: req.InstitutionalNumber, Password: req.Password,
		UserAgent: r.UserAgent(), IPAddress: h.clientIP(r),
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	if res.MFAChallenge != nil {
		// Password accepted, second factor pending: no token, no cookie, no session yet.
		httpx.JSON(w, http.StatusOK, mfaRequiredDTO{true, res.MFAChallenge.Token, res.MFAChallenge.ExpiresAt})
		return
	}
	h.respondAuth(w, res)
}

// refresh takes the token ONLY from the cookie; the body is never read, so a token in a body or a query
// string is ignored. A failed refresh does not touch the cookie: concurrent tabs share one cookie jar and
// the loser of a rotation race must not erase the cookie the winner has just set.
func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.Refresh(r.Context(), h.web.Cookie.read(r), r.UserAgent(), h.clientIP(r))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	h.respondAuth(w, res)
}

// logout ends the session named by the cookie and always deletes the cookie. It answers 204 whether or
// not there was a live session (nothing is revealed about why), so repeating it is harmless.
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	tokens := h.web.Cookie.readAll(r)
	if len(tokens) == 0 {
		tokens = []string{""}
	}
	for _, token := range tokens {
		if err := h.svc.Logout(r.Context(), token); err != nil {
			httpx.Error(w, r, err)
			return
		}
	}
	h.web.Cookie.clear(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	u, err := h.svc.Me(r.Context(), p)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toUserDTO(u))
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.ChangePassword(r.Context(), p, req.CurrentPassword, req.NewPassword); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		// Same response as an unknown user: do not reveal anything about ids.
		httpx.Error(w, r, domain.ErrUserNotFound)
		return
	}
	var req struct {
		TemporaryPassword string `json:"temporary_password"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.ResetPassword(r.Context(), p, id, req.TemporaryPassword); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstitutionalNumber string        `json:"institutional_number"`
		FirstName           string        `json:"first_name"`
		LastName            string        `json:"last_name"`
		Password            string        `json:"password"`
		Roles               []domain.Role `json:"roles"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	u, err := h.svc.CreateUser(r.Context(), p, application.CreateUserInput{
		InstitutionalNumber: req.InstitutionalNumber, FirstName: req.FirstName, LastName: req.LastName,
		Password: req.Password, Roles: req.Roles,
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, toUserDTO(u))
}

func domainError(code, msg string) *apperr.Error {
	return apperr.New(apperr.KindForbidden, code, msg)
}

// directoryEntryDTO is deliberately narrower than userDTO: no e-mail, no must_change_password and only
// the academic roles. It must never grow credential, session or security fields.
type directoryEntryDTO struct {
	ID                  uuid.UUID     `json:"id"`
	InstitutionalNumber string        `json:"institutional_number"`
	FirstName           string        `json:"first_name"`
	LastName            string        `json:"last_name"`
	Roles               []domain.Role `json:"roles"`
	IsActive            bool          `json:"is_active"`
}

// directoryFilter reads and validates the query string. The service validates again: this layer only
// turns text into typed values (and rejects an explicit limit=0, which must not mean "default").
func directoryFilter(r *http.Request) (domain.DirectoryFilter, error) {
	q := r.URL.Query()
	f := domain.DirectoryFilter{Query: q.Get("q"), Status: domain.DirectoryStatus(q.Get("status"))}
	if v := q.Get("role"); v != "" {
		role := domain.Role(v)
		f.Role = &role
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n == 0 {
			return f, domain.ErrInvalidPaging
		}
		f.Limit = n
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, domain.ErrInvalidPaging
		}
		f.Offset = n
	}
	return f, nil
}

func (h *Handler) listDirectory(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	f, err := directoryFilter(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	entries, total, err := h.svc.ListDirectory(r.Context(), p, f)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	nf, _ := f.Normalize() // already validated by the service; only to echo the effective paging
	out := make([]directoryEntryDTO, len(entries))
	for i, e := range entries {
		roles := e.Roles
		if roles == nil {
			roles = []domain.Role{}
		}
		out[i] = directoryEntryDTO{e.ID, e.InstitutionalNumber, e.FirstName, e.LastName, roles, e.IsActive}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"data": out, "total": total, "limit": nf.Limit, "offset": nf.Offset})
}
