// Package config loads and validates process configuration from environment
// variables. Missing critical values make startup fail fast.
package config

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the institution timezone must load on hosts without a zoneinfo database

	"github.com/edutrak/backend/internal/platform/httpx"
)

type Config struct {
	Env             string
	LogLevel        string
	HTTPPort        string
	DatabaseURL     string
	JWTSecret       []byte
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	// SessionAbsoluteTTL is the hard cap on a login counted from sign-in; refreshing never extends it.
	SessionAbsoluteTTL time.Duration
	QRTokenTTL         time.Duration
	// AuthAllowedOrigins are the only browser origins (exact scheme://host[:port]) that may call the
	// cookie-based endpoints login, refresh and logout. It is the CSRF allow-list and it is independent of
	// CORS: with Angular and the API behind one NGINX origin CORS stays empty but this list is still needed,
	// because browsers send Origin on same-origin POSTs too.
	AuthAllowedOrigins []string
	// AuthCookieInsecureDev is the only way to get a refresh cookie without Secure (and without the
	// __Secure- name prefix), for plain-http local development. It is rejected outside APP_ENV=development.
	AuthCookieInsecureDev bool
	// AllowedNetworks are the institutional networks from which attendance may be registered.
	AllowedNetworks []netip.Prefix
	// TrustedProxies are the only peers whose X-Forwarded-For header is honoured.
	TrustedProxies []netip.Prefix
	// CORSAllowedOrigins are the only browser origins allowed to call the API cross-origin
	// (exact scheme://host[:port]). Empty = no CORS headers at all. "*" is never accepted.
	CORSAllowedOrigins []string
	StorageDir         string
	MaxEvidenceMB      int
	// JustificationEvidenceRequired makes at least one evidence file mandatory for a request.
	// The institution has not confirmed it, so it is off by default.
	JustificationEvidenceRequired bool

	// Attendance. AttendanceAllowAnyNetwork disables the network check for QR check-ins and
	// is rejected when APP_ENV=production; an empty ALLOWED_NETWORKS otherwise allows nothing.
	AttendanceAllowAnyNetwork  bool
	AttendanceLateAfterMinutes int // default late threshold copied into each new session
	AttendanceLatesPerAbsence  int // default "N lates = 1 absence" copied into each new session
	// Analytics alert thresholds: technical proposals for the MVP, NOT institutional rules.
	AnalyticsAbsencesThreshold int // unjustified absences in one subject that raise UNJUSTIFIED_ABSENCES
	AnalyticsTrendWindow       int // sessions per window when comparing attendance
	AnalyticsTrendDropPoints   int // percentage points of drop that raise ATTENDANCE_DROP
	InstitutionTimezone        string
	InstitutionLocation        *time.Location // used to date attendance sessions

	// Login throttling (in-memory, per process).
	LoginMaxFailuresPerAccount int // failures per (account, client IP) per window
	LoginMaxFailuresPerIP      int // failures per client IP per window
	LoginRateWindow            time.Duration

	// DataEncryptionKey (DATA_ENCRYPTION_KEY, Base64 of 32 random bytes) encrypts TOTP secrets and recovery
	// phones at rest and keys the hashing of one-time codes. Required in production. Empty in development
	// switches MFA and recovery off. Losing it makes every enrolled authenticator unusable: back it up.
	DataEncryptionKey []byte
	// MFARequiredRoles are the roles that must enrol TOTP before using the API (MFA_REQUIRED_ROLES).
	MFARequiredRoles []string
	MFAChallengeTTL  time.Duration

	// Recovery delivery. A channel is offered only when its provider is configured.
	SMTP                  SMTPConfig
	Twilio                TwilioConfig
	RecoveryDevConsole    bool // development only: print codes to the log instead of delivering them
	RecoveryMaxPerAccount int  // recovery requests per account per window (counted whether or not it exists)
	RecoveryMaxPerIP      int
	RecoveryRateWindow    time.Duration
}

type SMTPConfig struct {
	Host, Username, Password, From, TLS string
	Port                                int
}

func (c SMTPConfig) Enabled() bool { return c.Host != "" }

type TwilioConfig struct {
	AccountSID, AuthUser, AuthToken, From, MessagingServiceSID string
}

func (c TwilioConfig) Enabled() bool { return c.AccountSID != "" && c.AuthToken != "" }

const minJWTSecretBytes = 32

// MaxSessionAbsoluteTTL is the approved MVP ceiling for the absolute life of a login (30 days). Raising it
// needs an explicit, authorized change of this constant, not just a different environment variable.
const MaxSessionAbsoluteTTL = 720 * time.Hour

// Environments are the only legitimate APP_ENV values. Matching is exact and case-sensitive on purpose:
// every production safeguard is keyed on "production", so a typo such as "Production" or "prod" must stop
// the process instead of silently skipping them. An unset or blank APP_ENV means "development" (the
// documented default); an unknown value is never mapped to anything.
const (
	EnvDevelopment = "development"
	EnvProduction  = "production"
)

// Load reads configuration using getenv (os.Getenv in production).
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	req := func(key string) string {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", key))
		}
		return v
	}
	opt := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	dur := func(key, def string) time.Duration {
		d, err := time.ParseDuration(opt(key, def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s must be a positive duration (e.g. 15m)", key))
		}
		return d
	}
	nets := func(key string) []netip.Prefix {
		p, err := ParsePrefixes(getenv(key))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
		return p
	}

	cfg := Config{
		Env:             opt("APP_ENV", "development"),
		LogLevel:        opt("LOG_LEVEL", "info"),
		HTTPPort:        opt("HTTP_PORT", "8080"),
		DatabaseURL:     req("DATABASE_URL"),
		AccessTokenTTL:  dur("ACCESS_TOKEN_TTL", "15m"),
		RefreshTokenTTL: dur("REFRESH_TOKEN_TTL", "168h"),
		QRTokenTTL:      dur("QR_TOKEN_TTL", "30s"),
		AllowedNetworks: nets("ALLOWED_NETWORKS"),
		TrustedProxies:  nets("TRUSTED_PROXIES"),
		StorageDir:      opt("STORAGE_DIR", "./data/evidence"),
	}

	if secret := req("JWT_SECRET"); secret != "" {
		if len(secret) < minJWTSecretBytes {
			errs = append(errs, fmt.Errorf("JWT_SECRET must be at least %d bytes", minJWTSecretBytes))
		}
		cfg.JWTSecret = []byte(secret)
	}
	for _, o := range strings.Split(getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o == "" {
			continue
		}
		if err := httpx.ValidateOrigin(o); err != nil {
			errs = append(errs, fmt.Errorf("CORS_ALLOWED_ORIGINS: %q: %w", o, err))
			continue
		}
		cfg.CORSAllowedOrigins = append(cfg.CORSAllowedOrigins, o)
	}
	for _, o := range strings.Split(getenv("AUTH_ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o == "" {
			continue
		}
		if err := httpx.ValidateOrigin(o); err != nil {
			errs = append(errs, fmt.Errorf("AUTH_ALLOWED_ORIGINS: %q: %w", o, err))
			continue
		}
		cfg.AuthAllowedOrigins = append(cfg.AuthAllowedOrigins, o)
	}
	cfg.SessionAbsoluteTTL = dur("SESSION_ABSOLUTE_TTL", "720h")
	if cfg.SessionAbsoluteTTL < cfg.RefreshTokenTTL {
		errs = append(errs, errors.New("SESSION_ABSOLUTE_TTL must not be shorter than REFRESH_TOKEN_TTL"))
	}
	if cfg.SessionAbsoluteTTL > MaxSessionAbsoluteTTL {
		errs = append(errs, errors.New("SESSION_ABSOLUTE_TTL must be at most 720h (30 days, the approved MVP maximum)"))
	}
	insecureCookie, err := strconv.ParseBool(opt("AUTH_COOKIE_INSECURE_DEV", "false"))
	if err != nil {
		errs = append(errs, errors.New("AUTH_COOKIE_INSECURE_DEV must be true or false"))
	}
	cfg.AuthCookieInsecureDev = insecureCookie
	if insecureCookie && cfg.Env != "development" {
		errs = append(errs, errors.New("AUTH_COOKIE_INSECURE_DEV is only allowed when APP_ENV=development"))
	}
	if len(cfg.AuthAllowedOrigins) == 0 && cfg.Env == "development" {
		// Convenience for local work only: the Angular dev server. Never applied to any other environment.
		cfg.AuthAllowedOrigins = []string{"http://localhost:4200"}
	}
	if port, err := strconv.Atoi(cfg.HTTPPort); err != nil || port < 1 || port > 65535 {
		errs = append(errs, errors.New("HTTP_PORT must be a valid port"))
	}
	mb, err := strconv.Atoi(opt("MAX_EVIDENCE_MB", "10"))
	if err != nil || mb < 1 || mb > 10 {
		errs = append(errs, errors.New("MAX_EVIDENCE_MB must be between 1 and 10"))
	}
	cfg.MaxEvidenceMB = mb

	positiveInt := func(key, def string) int {
		n, err := strconv.Atoi(opt(key, def))
		if err != nil || n < 1 {
			errs = append(errs, fmt.Errorf("%s must be a positive integer", key))
		}
		return n
	}
	cfg.LoginMaxFailuresPerAccount = positiveInt("LOGIN_MAX_FAILURES_PER_ACCOUNT", "5")
	// The IP limit is deliberately loose: a whole campus may share one public IP (NAT/proxy).
	cfg.LoginMaxFailuresPerIP = positiveInt("LOGIN_MAX_FAILURES_PER_IP", "150")
	cfg.LoginRateWindow = dur("LOGIN_RATE_WINDOW", "15m")

	if key := strings.TrimSpace(getenv("DATA_ENCRYPTION_KEY")); key != "" {
		k, err := base64KeyDecode(key)
		if err != nil {
			errs = append(errs, fmt.Errorf("DATA_ENCRYPTION_KEY: %w", err))
		}
		cfg.DataEncryptionKey = k
	} else if cfg.Env == EnvProduction {
		errs = append(errs, errors.New("DATA_ENCRYPTION_KEY is required when APP_ENV=production (openssl rand -base64 32)"))
	}
	for _, r := range strings.Split(getenv("MFA_REQUIRED_ROLES"), ",") {
		if r = strings.ToUpper(strings.TrimSpace(r)); r == "" {
			continue
		}
		switch r {
		case "ADMIN", "DIRECTOR", "TEACHER", "TUTOR", "STUDENT":
			cfg.MFARequiredRoles = append(cfg.MFARequiredRoles, r)
		default:
			errs = append(errs, fmt.Errorf("MFA_REQUIRED_ROLES: unknown role %q", r))
		}
	}
	if len(cfg.MFARequiredRoles) > 0 && len(cfg.DataEncryptionKey) == 0 {
		errs = append(errs, errors.New("MFA_REQUIRED_ROLES needs DATA_ENCRYPTION_KEY"))
	}
	cfg.MFAChallengeTTL = dur("MFA_CHALLENGE_TTL", "5m")
	if cfg.MFAChallengeTTL > 15*time.Minute {
		errs = append(errs, errors.New("MFA_CHALLENGE_TTL must be at most 15m"))
	}

	cfg.SMTP = SMTPConfig{
		Host: opt("SMTP_HOST", ""), Username: opt("SMTP_USERNAME", ""), Password: getenv("SMTP_PASSWORD"),
		From: opt("SMTP_FROM", ""), TLS: strings.ToLower(opt("SMTP_TLS", "starttls")),
	}
	if cfg.SMTP.Enabled() {
		port, err := strconv.Atoi(opt("SMTP_PORT", "587"))
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, errors.New("SMTP_PORT must be a valid port"))
		}
		cfg.SMTP.Port = port
		if cfg.SMTP.From == "" {
			errs = append(errs, errors.New("SMTP_FROM is required when SMTP_HOST is set"))
		}
		switch cfg.SMTP.TLS {
		case "starttls", "implicit":
		case "none":
			if cfg.Env == EnvProduction {
				errs = append(errs, errors.New("SMTP_TLS=none is not allowed when APP_ENV=production"))
			}
		default:
			errs = append(errs, errors.New("SMTP_TLS must be starttls, implicit or none"))
		}
	}
	cfg.Twilio = TwilioConfig{
		AccountSID: opt("TWILIO_ACCOUNT_SID", ""), AuthUser: opt("TWILIO_AUTH_USER", opt("TWILIO_ACCOUNT_SID", "")),
		AuthToken: getenv("TWILIO_AUTH_TOKEN"), From: opt("TWILIO_FROM", ""), MessagingServiceSID: opt("TWILIO_MESSAGING_SERVICE_SID", ""),
	}
	if cfg.Twilio.AccountSID != "" && (cfg.Twilio.AuthToken == "" || (cfg.Twilio.From == "" && cfg.Twilio.MessagingServiceSID == "")) {
		errs = append(errs, errors.New("TWILIO_ACCOUNT_SID needs TWILIO_AUTH_TOKEN and TWILIO_FROM (or TWILIO_MESSAGING_SERVICE_SID)"))
	}
	console, err := strconv.ParseBool(opt("RECOVERY_DEV_CONSOLE", "false"))
	if err != nil {
		errs = append(errs, errors.New("RECOVERY_DEV_CONSOLE must be true or false"))
	}
	cfg.RecoveryDevConsole = console
	if console && cfg.Env != EnvDevelopment {
		errs = append(errs, errors.New("RECOVERY_DEV_CONSOLE is only allowed when APP_ENV=development"))
	}
	if (cfg.SMTP.Enabled() || cfg.Twilio.Enabled() || console) && len(cfg.DataEncryptionKey) == 0 {
		errs = append(errs, errors.New("password recovery needs DATA_ENCRYPTION_KEY"))
	}
	cfg.RecoveryMaxPerAccount = positiveInt("RECOVERY_MAX_REQUESTS_PER_ACCOUNT", "5")
	cfg.RecoveryMaxPerIP = positiveInt("RECOVERY_MAX_REQUESTS_PER_IP", "100")
	cfg.RecoveryRateWindow = dur("RECOVERY_RATE_WINDOW", "1h")

	required, err := strconv.ParseBool(opt("JUSTIFICATION_EVIDENCE_REQUIRED", "false"))
	if err != nil {
		errs = append(errs, errors.New("JUSTIFICATION_EVIDENCE_REQUIRED must be true or false"))
	}
	cfg.JustificationEvidenceRequired = required
	cfg.AttendanceLateAfterMinutes = positiveInt("ATTENDANCE_LATE_AFTER_MINUTES", "15")
	cfg.AttendanceLatesPerAbsence = positiveInt("ATTENDANCE_LATES_PER_ABSENCE", "3")
	cfg.AnalyticsAbsencesThreshold = positiveInt("ANALYTICS_ABSENCES_THRESHOLD", "3")
	cfg.AnalyticsTrendWindow = positiveInt("ANALYTICS_TREND_WINDOW", "5")
	cfg.AnalyticsTrendDropPoints = positiveInt("ANALYTICS_TREND_DROP_POINTS", "20")
	if cfg.AnalyticsTrendWindow > 50 {
		errs = append(errs, fmt.Errorf("ANALYTICS_TREND_WINDOW must be at most 50"))
	}
	if cfg.AnalyticsTrendDropPoints > 100 {
		errs = append(errs, fmt.Errorf("ANALYTICS_TREND_DROP_POINTS must be at most 100"))
	}
	cfg.InstitutionTimezone = opt("INSTITUTION_TIMEZONE", "America/Mexico_City")
	if loc, err := time.LoadLocation(cfg.InstitutionTimezone); err != nil {
		errs = append(errs, fmt.Errorf("INSTITUTION_TIMEZONE %q is not a valid IANA timezone", cfg.InstitutionTimezone))
	} else {
		cfg.InstitutionLocation = loc
	}
	if cfg.QRTokenTTL < 5*time.Second || cfg.QRTokenTTL > 5*time.Minute {
		errs = append(errs, errors.New("QR_TOKEN_TTL must be between 5s and 5m"))
	}
	allowAny, err := strconv.ParseBool(opt("ATTENDANCE_ALLOW_ANY_NETWORK", "false"))
	if err != nil {
		errs = append(errs, errors.New("ATTENDANCE_ALLOW_ANY_NETWORK must be true or false"))
	}
	cfg.AttendanceAllowAnyNetwork = allowAny
	if cfg.Env != EnvDevelopment && cfg.Env != EnvProduction {
		errs = append(errs, fmt.Errorf("APP_ENV must be exactly %q or %q (got %q)", EnvDevelopment, EnvProduction, cfg.Env))
	}
	if cfg.Env == "production" {
		// Production must never fall back to "any network": it needs explicit institutional ranges.
		if allowAny {
			errs = append(errs, errors.New("ATTENDANCE_ALLOW_ANY_NETWORK cannot be enabled when APP_ENV=production"))
		}
		if len(cfg.AllowedNetworks) == 0 {
			errs = append(errs, errors.New("ALLOWED_NETWORKS is required when APP_ENV=production"))
		}
		// Example values copied from .env.example / docker-compose must never reach production.
		if isPlaceholderSecret(string(cfg.JWTSecret)) {
			errs = append(errs, errors.New("JWT_SECRET looks like a documentation placeholder; generate a real one (openssl rand -base64 48)"))
		}
		if strings.Contains(cfg.DatabaseURL, "edutrak_dev_password") || strings.Contains(cfg.DatabaseURL, "edutrak_ci_password") {
			errs = append(errs, errors.New("DATABASE_URL uses the development/CI example password; use a real credential in production"))
		}
		for _, o := range cfg.CORSAllowedOrigins {
			if strings.HasPrefix(o, "http://") && !strings.HasPrefix(o, "http://localhost") && !strings.HasPrefix(o, "http://127.0.0.1") {
				errs = append(errs, fmt.Errorf("CORS_ALLOWED_ORIGINS: %s is plain http; use https in production", o))
			}
		}
		// The refresh cookie is an ambient credential: production needs an explicit https allow-list (no
		// localhost, no plain http) and may never run with the insecure-cookie escape hatch.
		if len(cfg.AuthAllowedOrigins) == 0 {
			errs = append(errs, errors.New("AUTH_ALLOWED_ORIGINS is required when APP_ENV=production (the public https origin of the web app)"))
		}
		for _, o := range cfg.AuthAllowedOrigins {
			if !strings.HasPrefix(o, "https://") {
				errs = append(errs, fmt.Errorf("AUTH_ALLOWED_ORIGINS: %s must be https in production", o))
			}
		}
		// Evidence must live outside the web root: require an explicit absolute directory.
		if getenv("STORAGE_DIR") == "" || !filepath.IsAbs(cfg.StorageDir) {
			errs = append(errs, errors.New("STORAGE_DIR must be set to an absolute private directory when APP_ENV=production"))
		}
		for _, n := range cfg.AllowedNetworks {
			if n.Bits() == 0 {
				errs = append(errs, fmt.Errorf("ALLOWED_NETWORKS contains %s, which matches every address", n))
			}
		}
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

func base64KeyDecode(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) != 32 {
				return nil, fmt.Errorf("must decode to exactly 32 bytes (got %d)", len(b))
			}
			return b, nil
		}
	}
	return nil, errors.New("must be Base64 (openssl rand -base64 32)")
}

// isPlaceholderSecret detects the documentation values shipped in .env.example.
func isPlaceholderSecret(s string) bool {
	l := strings.ToLower(s)
	if l == "" {
		return false
	}
	return strings.Contains(l, "change-me") || strings.Contains(l, "changeme") || strings.Contains(l, "example") ||
		strings.Count(l, string(l[0])) == len(l) // a single repeated character
}

// ParsePrefixes parses a comma-separated list of CIDRs or single IPs.
func ParsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if p, err := netip.ParsePrefix(part); err == nil {
			out = append(out, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(part)
		if err != nil {
			return nil, fmt.Errorf("invalid network %q", part)
		}
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

// LoadDotEnv sets variables from a KEY=VALUE file without overriding variables
// already present in the environment. A missing file is not an error.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if _, set := os.LookupEnv(key); !set {
			if err := os.Setenv(key, val); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}
