// Package app is the composition root: it wires adapters into use cases and
// routes. It is the only place that knows every concrete implementation.
package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	acadhttp "github.com/edutrak/backend/internal/academic/adapters/http"
	acadpg "github.com/edutrak/backend/internal/academic/adapters/postgres"
	acadapp "github.com/edutrak/backend/internal/academic/application"
	analyticshttp "github.com/edutrak/backend/internal/analytics/adapters/http"
	analyticspg "github.com/edutrak/backend/internal/analytics/adapters/postgres"
	analyticsapp "github.com/edutrak/backend/internal/analytics/application"
	analyticsdomain "github.com/edutrak/backend/internal/analytics/domain"
	attendancehttp "github.com/edutrak/backend/internal/attendance/adapters/http"
	attendancenet "github.com/edutrak/backend/internal/attendance/adapters/network"
	attendancepg "github.com/edutrak/backend/internal/attendance/adapters/postgres"
	attendancesec "github.com/edutrak/backend/internal/attendance/adapters/security"
	attendanceapp "github.com/edutrak/backend/internal/attendance/application"
	auditpg "github.com/edutrak/backend/internal/audit/adapters/postgres"
	gradeshttp "github.com/edutrak/backend/internal/grades/adapters/http"
	gradespg "github.com/edutrak/backend/internal/grades/adapters/postgres"
	gradesapp "github.com/edutrak/backend/internal/grades/application"
	iddelivery "github.com/edutrak/backend/internal/identity/adapters/delivery"
	idhttp "github.com/edutrak/backend/internal/identity/adapters/http"
	idpg "github.com/edutrak/backend/internal/identity/adapters/postgres"
	idratelimit "github.com/edutrak/backend/internal/identity/adapters/ratelimit"
	idsecurity "github.com/edutrak/backend/internal/identity/adapters/security"
	idapp "github.com/edutrak/backend/internal/identity/application"
	iddomain "github.com/edutrak/backend/internal/identity/domain"
	idports "github.com/edutrak/backend/internal/identity/ports"
	justattendance "github.com/edutrak/backend/internal/justifications/adapters/attendance"
	justhttp "github.com/edutrak/backend/internal/justifications/adapters/http"
	justpg "github.com/edutrak/backend/internal/justifications/adapters/postgres"
	juststorage "github.com/edutrak/backend/internal/justifications/adapters/storage"
	justapp "github.com/edutrak/backend/internal/justifications/application"
	"github.com/edutrak/backend/internal/platform/config"
	"github.com/edutrak/backend/internal/platform/database"
	"github.com/edutrak/backend/internal/platform/httpx"
	tutoringhttp "github.com/edutrak/backend/internal/tutoring/adapters/http"
	tutoringpg "github.com/edutrak/backend/internal/tutoring/adapters/postgres"
	tutoringapp "github.com/edutrak/backend/internal/tutoring/application"
	"github.com/google/uuid"
)

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// NewIdentityService builds the identity use cases on top of PostgreSQL. MFA and password recovery are
// wired only when DATA_ENCRYPTION_KEY is configured (always, in production).
func NewIdentityService(db *database.DB, cfg config.Config, log ...*slog.Logger) (*idapp.Service, error) {
	tokens, err := idsecurity.NewJWTTokenService(cfg.JWTSecret, cfg.AccessTokenTTL)
	if err != nil {
		return nil, err
	}
	clock := systemClock{}
	limiter := idratelimit.New(clock,
		idratelimit.Rule{MaxFailures: cfg.LoginMaxFailuresPerAccount, Window: cfg.LoginRateWindow},
		idratelimit.Rule{MaxFailures: cfg.LoginMaxFailuresPerIP, Window: cfg.LoginRateWindow})
	users := idpg.NewUserRepository(db)
	deps := idapp.Deps{
		Limiter:            limiter,
		Users:              users,
		Directory:          users,
		Sessions:           idpg.NewSessionRepository(db),
		Hasher:             idsecurity.NewArgon2Hasher(idsecurity.DefaultArgon2Params),
		Tokens:             tokens,
		Clock:              clock,
		Audit:              auditpg.NewRecorder(db),
		Tx:                 db,
		NewID:              uuid.New,
		RefreshTTL:         cfg.RefreshTokenTTL,
		SessionAbsoluteTTL: cfg.SessionAbsoluteTTL,
	}
	if len(log) > 0 {
		deps.Logger = log[0]
	}
	if len(cfg.DataEncryptionKey) > 0 {
		box, err := idsecurity.NewSecretBox(cfg.DataEncryptionKey)
		if err != nil {
			return nil, err
		}
		deps.Box = box
		deps.MFA = idpg.NewMFARepository(db)
		deps.Phones = idpg.NewPhoneRepository(db)
		deps.Questions = idpg.NewSecretQuestionRepository(db)
		deps.Recovery = idpg.NewRecoveryRepository(db)
		deps.MFAChallengeTTL = cfg.MFAChallengeTTL
		for _, r := range cfg.MFARequiredRoles {
			deps.MFARequiredRoles = append(deps.MFARequiredRoles, iddomain.Role(r))
		}
		deps.RecoveryLimiter = idratelimit.New(clock,
			idratelimit.Rule{MaxFailures: cfg.RecoveryMaxPerAccount, Window: cfg.RecoveryRateWindow},
			idratelimit.Rule{MaxFailures: cfg.RecoveryMaxPerIP, Window: cfg.RecoveryRateWindow})
		deps.Senders, err = recoverySenders(cfg, deps.Logger)
		if err != nil {
			return nil, err
		}
	}
	return idapp.NewService(deps)
}

// recoverySenders builds the delivery adapter of every configured channel.
func recoverySenders(cfg config.Config, log *slog.Logger) (map[iddomain.RecoveryMethod]idports.CodeSender, error) {
	out := map[iddomain.RecoveryMethod]idports.CodeSender{}
	if cfg.SMTP.Enabled() {
		s, err := iddelivery.NewSMTPSender(iddelivery.SMTPConfig{
			Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, Username: cfg.SMTP.Username, Password: cfg.SMTP.Password,
			From: cfg.SMTP.From, ImplicitTLS: cfg.SMTP.TLS == "implicit", InsecureNoTLS: cfg.SMTP.TLS == "none",
		})
		if err != nil {
			return nil, err
		}
		out[iddomain.RecoveryEmail] = s
	}
	if cfg.Twilio.Enabled() {
		tc := iddelivery.TwilioConfig{AccountSID: cfg.Twilio.AccountSID, AuthUser: cfg.Twilio.AuthUser, AuthSecret: cfg.Twilio.AuthToken,
			From: cfg.Twilio.From, MessagingServiceSID: cfg.Twilio.MessagingServiceSID}
		sms, err := iddelivery.NewTwilioSMS(tc)
		if err != nil {
			return nil, err
		}
		out[iddomain.RecoverySMS] = sms
		if cfg.Twilio.From != "" { // voice calls need a number, a messaging service is not enough
			voice, err := iddelivery.NewTwilioVoice(tc)
			if err != nil {
				return nil, err
			}
			out[iddomain.RecoveryCall] = voice
		}
	}
	if cfg.RecoveryDevConsole && log != nil {
		for _, m := range []iddomain.RecoveryMethod{iddomain.RecoveryEmail, iddomain.RecoverySMS, iddomain.RecoveryCall} {
			if out[m] == nil {
				out[m] = iddelivery.ConsoleSender{Log: log, Method: string(m)}
			}
		}
	}
	return out, nil
}

// NewAcademicService builds the academic use cases on top of PostgreSQL.
func NewAcademicService(db *database.DB) *acadapp.Service {
	return acadapp.NewService(acadapp.Deps{
		Catalog:            acadpg.NewCatalogRepository(db),
		Terms:              acadpg.NewTermRepository(db),
		Groups:             acadpg.NewGroupRepository(db),
		Assignments:        acadpg.NewAssignmentRepository(db),
		SubjectEnrollments: acadpg.NewSubjectEnrollmentRepository(db),
		Users:              acadpg.NewUserDirectory(db),
		Audit:              auditpg.NewRecorder(db),
		Tx:                 db,
		NewID:              uuid.New,
	})
}

// NewGradesService builds the grades use cases on top of PostgreSQL.
func NewGradesService(db *database.DB) *gradesapp.Service {
	return gradesapp.NewService(gradesapp.Deps{
		Grades:   gradespg.NewRepository(db),
		Academic: gradespg.NewAcademicReader(db),
		Audit:    auditpg.NewRecorder(db),
		Tx:       db,
		NewID:    uuid.New,
	})
}

// NewAttendanceService builds the attendance use cases on top of PostgreSQL.
// The QR network check allows only the configured institutional networks; the
// "allow any" switch is ignored in production even if it somehow reached here.
func NewAttendanceService(db *database.DB, cfg config.Config) *attendanceapp.Service {
	allowAny := cfg.AttendanceAllowAnyNetwork && cfg.Env != "production"
	return attendanceapp.NewService(attendanceapp.Deps{
		Repo:                    attendancepg.NewRepository(db),
		Academic:                attendancepg.NewAcademicReader(db),
		Tokens:                  attendancesec.NewQRTokens(),
		Network:                 attendancenet.New(cfg.AllowedNetworks, allowAny),
		Clock:                   systemClock{},
		Audit:                   auditpg.NewRecorder(db),
		Tx:                      db,
		NewID:                   uuid.New,
		QRTTL:                   cfg.QRTokenTTL,
		DefaultLateAfterMinutes: cfg.AttendanceLateAfterMinutes,
		DefaultLatesPerAbsence:  cfg.AttendanceLatesPerAbsence,
		Location:                cfg.InstitutionLocation,
	})
}

// maxEvidenceBytes is the per-file limit (MAX_EVIDENCE_MB, at most 10 MiB; 10 when unset).
func maxEvidenceBytes(cfg config.Config) int64 {
	if cfg.MaxEvidenceMB < 1 || cfg.MaxEvidenceMB > 10 {
		return 10 << 20
	}
	return int64(cfg.MaxEvidenceMB) << 20
}

// NewJustificationsService builds the justification use cases. Evidence goes to the private
// directory STORAGE_DIR; the only write into attendance data is the Attendance module's own
// JustifyAbsence use case, reached through the gateway.
func NewJustificationsService(db *database.DB, cfg config.Config, log *slog.Logger) (*justapp.Service, error) {
	store, err := juststorage.New(cfg.StorageDir)
	if err != nil {
		return nil, err
	}
	return justapp.NewService(justapp.Deps{
		Repo:             justpg.NewRepository(db),
		Attendance:       justattendance.NewGateway(NewAttendanceService(db, cfg)),
		Storage:          store,
		Audit:            auditpg.NewRecorder(db),
		Tx:               db,
		NewID:            uuid.New,
		Log:              log,
		MaxEvidenceBytes: maxEvidenceBytes(cfg),
		EvidenceRequired: cfg.JustificationEvidenceRequired,
	}), nil
}

// NewTutoringService builds the tutoring use cases. Academic, Grades, Attendance and
// Justifications data are read through the overview reader; nothing is duplicated.
func NewTutoringService(db *database.DB, cfg config.Config) *tutoringapp.Service {
	return tutoringapp.NewService(tutoringapp.Deps{
		Repo:      tutoringpg.NewRepository(db),
		Overviews: tutoringpg.NewOverviewReader(db),
		Audit:     auditpg.NewRecorder(db),
		Tx:        db,
		Clock:     systemClock{},
		NewID:     uuid.New,
		Location:  cfg.InstitutionLocation,
	})
}

// NewAnalyticsService builds the analytics use cases. Indicators are derived from the other
// modules' tables on every read; the only table Analytics writes is alerts.
func NewAnalyticsService(db *database.DB, cfg config.Config) *analyticsapp.Service {
	return analyticsapp.NewService(analyticsapp.Deps{
		Facts:  analyticspg.NewFacts(db),
		Alerts: analyticspg.NewAlerts(db),
		Audit:  auditpg.NewRecorder(db),
		Tx:     db,
		Clock:  systemClock{},
		NewID:  uuid.New,
		Rules: analyticsdomain.Rules{
			AbsencesThreshold: cfg.AnalyticsAbsencesThreshold, TrendWindow: cfg.AnalyticsTrendWindow, TrendDropPoints: cfg.AnalyticsTrendDropPoints,
		},
	})
}

// NewHTTPHandler returns the full API handler.
func NewHTTPHandler(db *database.DB, cfg config.Config, log *slog.Logger) (http.Handler, error) {
	identity, err := NewIdentityService(db, cfg, log)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			httpx.LoggerFrom(r.Context()).Error("readiness check failed", "error", err)
			httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	idhttp.NewHandler(identity, cfg.TrustedProxies, idhttp.WebConfig{
		Cookie:         idhttp.NewCookieConfig(cfg.AuthCookieInsecureDev),
		AllowedOrigins: cfg.AuthAllowedOrigins,
	}).Register(mux)
	acadhttp.NewHandler(NewAcademicService(db), identity).Register(mux)
	gradeshttp.NewHandler(NewGradesService(db), identity).Register(mux)
	justifications, err := NewJustificationsService(db, cfg, log)
	if err != nil {
		return nil, err
	}
	justhttp.NewHandler(justifications, identity, maxEvidenceBytes(cfg)).Register(mux)
	attendancehttp.NewHandler(NewAttendanceService(db, cfg), identity, cfg.TrustedProxies).Register(mux)
	tutoringhttp.NewHandler(NewTutoringService(db, cfg), identity).Register(mux)
	analyticshttp.NewHandler(NewAnalyticsService(db, cfg), identity).Register(mux)
	// Outermost first: request id/recover/log, security headers, CORS (credentials only for the auth origins),
	// then routes (JSON 404/405). CSRF checks sit on the cookie endpoints themselves.
	return httpx.Base(log, httpx.SecurityHeaders(httpx.CORSWithCredentials(cfg.CORSAllowedOrigins, cfg.AuthAllowedOrigins, httpx.JSONFallback(mux)))), nil
}
