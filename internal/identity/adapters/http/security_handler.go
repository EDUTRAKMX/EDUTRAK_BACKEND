package http

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/edutrak/backend/internal/identity/application"
	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/edutrak/backend/internal/platform/httpx"
	"github.com/google/uuid"
)

// SecurityService is the MFA, session-management and recovery part of the application layer.
type SecurityService interface {
	CompleteMFALogin(ctx context.Context, in application.MFALoginInput) (*application.AuthResult, error)
	BeginMFAEnrollment(ctx context.Context, p domain.Principal, password string) (*application.MFAEnrollment, error)
	ConfirmMFAEnrollment(ctx context.Context, p domain.Principal, code string) ([]string, error)
	DisableMFA(ctx context.Context, p domain.Principal, password, code string) error
	RegenerateBackupCodes(ctx context.Context, p domain.Principal, password, code string) ([]string, error)
	ResetUserMFA(ctx context.Context, p domain.Principal, targetID uuid.UUID) error
	ListSessions(ctx context.Context, p domain.Principal) ([]domain.SessionInfo, error)
	RevokeSession(ctx context.Context, p domain.Principal, familyID uuid.UUID) error
	RevokeOtherSessions(ctx context.Context, p domain.Principal) error
	SecuritySummary(ctx context.Context, p domain.Principal) (*application.SecuritySummary, error)
	RecoveryMethods() []domain.RecoveryMethod
	RequestRecovery(ctx context.Context, identifier string, method domain.RecoveryMethod, ip string) (*application.RecoveryTicket, error)
	VerifyRecoveryCode(ctx context.Context, id uuid.UUID, code, ip string) (*application.RecoveryVerified, error)
	ResetPasswordWithRecovery(ctx context.Context, resetToken, newPassword, answer, ip string) error
	StartPhoneVerification(ctx context.Context, p domain.Principal, password, phone string) error
	ConfirmPhone(ctx context.Context, p domain.Principal, code string) error
	RemovePhone(ctx context.Context, p domain.Principal, password string) error
	SetSecretQuestion(ctx context.Context, p domain.Principal, password, questionCode, answer string) error
	RemoveSecretQuestion(ctx context.Context, p domain.Principal, password string) error
}

type mfaRequiredDTO struct {
	MFARequired        bool      `json:"mfa_required"`
	ChallengeToken     string    `json:"challenge_token"`
	ChallengeExpiresAt time.Time `json:"challenge_expires_at"`
}

func (h *Handler) registerSecurity(mux *http.ServeMux) {
	// Anonymous steps of login and recovery: Origin-checked like login.
	mux.Handle("POST /api/auth/mfa/verify", h.csrf(h.mfaVerify))
	mux.Handle("GET /api/auth/recovery/methods", http.HandlerFunc(h.recoveryMethods))
	mux.Handle("POST /api/auth/recovery/request", h.csrf(h.recoveryRequest))
	mux.Handle("POST /api/auth/recovery/verify", h.csrf(h.recoveryVerify))
	mux.Handle("POST /api/auth/recovery/reset", h.csrf(h.recoveryReset))

	// Settings reachable even while the account still has to enrol MFA or change its password.
	pending := func(f http.HandlerFunc) http.Handler { return AuthenticateAllowingPasswordChange(h.svc, f) }
	mux.Handle("GET /api/auth/security", pending(h.securitySummary))
	mux.Handle("POST /api/auth/mfa/enroll", pending(h.mfaEnroll))
	mux.Handle("POST /api/auth/mfa/confirm", pending(h.mfaConfirm))

	full := func(f http.HandlerFunc) http.Handler { return Authenticate(h.svc, f) }
	mux.Handle("POST /api/auth/mfa/disable", full(h.mfaDisable))
	mux.Handle("POST /api/auth/mfa/backup-codes", full(h.mfaBackupCodes))
	mux.Handle("GET /api/auth/sessions", full(h.listSessions))
	mux.Handle("DELETE /api/auth/sessions/{id}", full(h.revokeSession))
	mux.Handle("DELETE /api/auth/sessions", full(h.revokeOtherSessions))
	mux.Handle("PUT /api/auth/phone", full(h.phoneStart))
	mux.Handle("POST /api/auth/phone/verify", full(h.phoneConfirm))
	mux.Handle("POST /api/auth/phone/remove", full(h.phoneRemove))
	mux.Handle("PUT /api/auth/secret-question", full(h.secretQuestionSet))
	mux.Handle("POST /api/auth/secret-question/remove", full(h.secretQuestionRemove))
	mux.Handle("DELETE /api/admin/users/{id}/mfa",
		Authenticate(h.svc, RequireRoles(http.HandlerFunc(h.adminResetMFA), domain.RoleAdmin)))
}

func (h *Handler) mfaVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChallengeToken string `json:"challenge_token"`
		Code           string `json:"code"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	res, err := h.svc.CompleteMFALogin(r.Context(), application.MFALoginInput{
		ChallengeToken: req.ChallengeToken, Code: req.Code, UserAgent: r.UserAgent(), IPAddress: h.clientIP(r),
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	h.respondAuth(w, res)
}

// --- security summary and MFA --------------------------------------------------------------------------

type questionDTO struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

func (h *Handler) securitySummary(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	sum, err := h.svc.SecuritySummary(r.Context(), p)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	qs := make([]questionDTO, len(sum.AvailableQuestions))
	for i, q := range sum.AvailableQuestions {
		qs[i] = questionDTO{q.Code, q.Text}
	}
	methods := sum.RecoveryMethods
	if methods == nil {
		methods = []domain.RecoveryMethod{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"mfa": map[string]any{
			"available": sum.MFAAvailable, "enabled": sum.MFAEnabled, "enrollment_pending": sum.MFAEnrollmentPending,
			"required_by_policy": sum.MFARequiredByPolicy, "backup_codes_remaining": sum.BackupCodesRemaining,
		},
		"phone":            map[string]any{"configured": sum.PhoneHint != "", "hint": sum.PhoneHint, "pending": sum.PhonePending},
		"secret_question":  map[string]any{"configured": sum.SecretQuestionCode != "", "code": sum.SecretQuestionCode},
		"recovery_methods": methods, "available_questions": qs,
	})
}

func (h *Handler) mfaEnroll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	e, err := h.svc.BeginMFAEnrollment(r.Context(), p, req.Password)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"secret": e.Secret, "otpauth_uri": e.OTPAuthURI})
}

func (h *Handler) mfaConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	codes, err := h.svc.ConfirmMFAEnrollment(r.Context(), p, req.Code)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"backup_codes": codes})
}

type passwordCodeReq struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

func (h *Handler) mfaDisable(w http.ResponseWriter, r *http.Request) {
	var req passwordCodeReq
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.DisableMFA(r.Context(), p, req.Password, req.Code); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) mfaBackupCodes(w http.ResponseWriter, r *http.Request) {
	var req passwordCodeReq
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	codes, err := h.svc.RegenerateBackupCodes(r.Context(), p, req.Password, req.Code)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"backup_codes": codes})
}

func (h *Handler) adminResetMFA(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.Error(w, r, domain.ErrUserNotFound)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.ResetUserMFA(r.Context(), p, id); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- sessions ------------------------------------------------------------------------------------------

type deviceDTO struct {
	Browser string `json:"browser"`
	OS      string `json:"os"`
	Kind    string `json:"kind"` // desktop | mobile | unknown
}

type sessionDTO struct {
	ID           uuid.UUID `json:"id"`
	Current      bool      `json:"current"`
	StartedAt    time.Time `json:"started_at"`
	LastActiveAt time.Time `json:"last_active_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	Device       deviceDTO `json:"device"`
	IPHint       string    `json:"ip_hint"`
}

func (h *Handler) listSessions(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	list, err := h.svc.ListSessions(r.Context(), p)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := make([]sessionDTO, len(list))
	for i, s := range list {
		out[i] = sessionDTO{s.ID, s.Current, s.StartedAt, s.LastActive, s.ExpiresAt, describeDevice(s.UserAgent), maskIP(s.IPAddress)}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"data": out})
}

func (h *Handler) revokeSession(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.Error(w, r, domain.ErrSessionNotFound)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.RevokeSession(r.Context(), p, id); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) revokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.RevokeOtherSessions(r.Context(), p); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// describeDevice reads only coarse, non-identifying product tokens from the User-Agent the browser already
// sent. It builds no fingerprint and stores nothing new.
func describeDevice(ua string) deviceDTO {
	d := deviceDTO{Browser: "Navegador desconocido", OS: "Sistema desconocido", Kind: "unknown"}
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "edg/"):
		d.Browser = "Microsoft Edge"
	case strings.Contains(l, "opr/") || strings.Contains(l, "opera"):
		d.Browser = "Opera"
	case strings.Contains(l, "firefox/"):
		d.Browser = "Firefox"
	case strings.Contains(l, "chrome/") || strings.Contains(l, "crios/"):
		d.Browser = "Chrome"
	case strings.Contains(l, "safari/"):
		d.Browser = "Safari"
	}
	switch {
	case strings.Contains(l, "android"):
		d.OS, d.Kind = "Android", "mobile"
	case strings.Contains(l, "iphone") || strings.Contains(l, "ipad") || strings.Contains(l, "ios"):
		d.OS, d.Kind = "iOS", "mobile"
	case strings.Contains(l, "windows"):
		d.OS, d.Kind = "Windows", "desktop"
	case strings.Contains(l, "mac os x") || strings.Contains(l, "macintosh"):
		d.OS, d.Kind = "macOS", "desktop"
	case strings.Contains(l, "linux") || strings.Contains(l, "x11"):
		d.OS, d.Kind = "Linux", "desktop"
	}
	return d
}

// maskIP keeps the network part only (IPv4 /24, IPv6 /48). It is a hint to recognise a place, not a
// location, and never the full address.
func maskIP(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ""
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.Mask(net.CIDRMask(24, 32)).String() + "/24"
	}
	return parsed.Mask(net.CIDRMask(48, 128)).String() + "/48"
}

// --- phone and secret question ------------------------------------------------------------------------

func (h *Handler) phoneStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Phone    string `json:"phone"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.StartPhoneVerification(r.Context(), p, req.Password, req.Phone); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) phoneConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.ConfirmPhone(r.Context(), p, req.Code); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) phoneRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.RemovePhone(r.Context(), p, req.Password); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) secretQuestionSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password     string `json:"password"`
		QuestionCode string `json:"question_code"`
		Answer       string `json:"answer"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.SetSecretQuestion(r.Context(), p, req.Password, req.QuestionCode, req.Answer); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) secretQuestionRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := h.svc.RemoveSecretQuestion(r.Context(), p, req.Password); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- password recovery (anonymous) ---------------------------------------------------------------------

func (h *Handler) recoveryMethods(w http.ResponseWriter, r *http.Request) {
	m := h.svc.RecoveryMethods()
	if m == nil {
		m = []domain.RecoveryMethod{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"methods": m})
}

func (h *Handler) recoveryRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Identifier string `json:"identifier"`
		Method     string `json:"method"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	t, err := h.svc.RequestRecovery(r.Context(), req.Identifier, domain.RecoveryMethod(strings.ToUpper(req.Method)), h.clientIP(r))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"recovery_id": t.ID, "expires_at": t.ExpiresAt})
}

func (h *Handler) recoveryVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RecoveryID string `json:"recovery_id"`
		Code       string `json:"code"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	id, err := uuid.Parse(req.RecoveryID)
	if err != nil {
		httpx.Error(w, r, domain.ErrInvalidRecovery)
		return
	}
	v, err := h.svc.VerifyRecoveryCode(r.Context(), id, req.Code, h.clientIP(r))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := map[string]any{"reset_token": v.ResetToken, "expires_at": v.ExpiresAt, "secret_question": nil}
	if v.Question != nil {
		out["secret_question"] = questionDTO{v.Question.Code, v.Question.Text}
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (h *Handler) recoveryReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResetToken   string `json:"reset_token"`
		NewPassword  string `json:"new_password"`
		SecretAnswer string `json:"secret_answer"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	if err := h.svc.ResetPasswordWithRecovery(r.Context(), req.ResetToken, req.NewPassword, req.SecretAnswer, h.clientIP(r)); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
