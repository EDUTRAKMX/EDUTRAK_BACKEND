package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bareEnv has only the two mandatory variables, so the authentication defaults are visible.
func bareEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL": "postgres://u:p@localhost:5432/db",
		"JWT_SECRET":   "k3Zp9Qv1Lm8Xt4Rw7Yb2Nc6Hd5Gf0Ja!",
	}
}

func absStorageDir() string {
	abs, _ := filepath.Abs(".")
	return abs
}

func prodEnv() map[string]string {
	m := validEnv()
	m["APP_ENV"] = "production"
	m["STORAGE_DIR"] = absStorageDir()
	m["ALLOWED_NETWORKS"] = "192.0.2.0/24"
	return m
}

func TestSessionLifetimeConfig(t *testing.T) {
	t.Run("defaults: 15m access, 7d inactivity, 30d absolute", func(t *testing.T) {
		cfg, err := Load(env(bareEnv()))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.AccessTokenTTL != 15*time.Minute || cfg.RefreshTokenTTL != 168*time.Hour || cfg.SessionAbsoluteTTL != 720*time.Hour {
			t.Fatalf("lifetimes: access=%v inactivity=%v absolute=%v", cfg.AccessTokenTTL, cfg.RefreshTokenTTL, cfg.SessionAbsoluteTTL)
		}
	})
	t.Run("the ceiling is exactly 30 days and shorter values are allowed", func(t *testing.T) {
		for _, v := range []string{"720h", "336h", "168h"} { // 168h = REFRESH_TOKEN_TTL: the smallest compatible value
			m := bareEnv()
			m["SESSION_ABSOLUTE_TTL"] = v
			if _, err := Load(env(m)); err != nil {
				t.Errorf("%s must be accepted: %v", v, err)
			}
		}
		if MaxSessionAbsoluteTTL != 720*time.Hour {
			t.Fatalf("ceiling = %v", MaxSessionAbsoluteTTL)
		}
	})
	t.Run("absolute limit is configurable", func(t *testing.T) {
		m := bareEnv()
		m["SESSION_ABSOLUTE_TTL"] = "240h"
		cfg, err := Load(env(m))
		if err != nil || cfg.SessionAbsoluteTTL != 240*time.Hour {
			t.Fatalf("cfg=%v err=%v", cfg.SessionAbsoluteTTL, err)
		}
	})
	for name, tc := range map[string]struct{ key, val, want string }{
		"shorter than the inactivity window": {"SESSION_ABSOLUTE_TTL", "24h", "must not be shorter"},
		"zero":                               {"SESSION_ABSOLUTE_TTL", "0s", "SESSION_ABSOLUTE_TTL"},
		"negative":                           {"SESSION_ABSOLUTE_TTL", "-5h", "SESSION_ABSOLUTE_TTL"},
		"garbage":                            {"SESSION_ABSOLUTE_TTL", "forever", "SESSION_ABSOLUTE_TTL"},
		"more than 30 days":                  {"SESSION_ABSOLUTE_TTL", "721h", "at most 720h"},
		"a year":                             {"SESSION_ABSOLUTE_TTL", "8760h", "at most 720h"},
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			m := bareEnv()
			m[tc.key] = tc.val
			if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("a longer inactivity window than the absolute limit is refused", func(t *testing.T) {
		m := bareEnv()
		m["REFRESH_TOKEN_TTL"] = "1000h"
		if _, err := Load(env(m)); err == nil {
			t.Fatal("inactivity window beyond the default absolute limit must be refused")
		}
	})
}

func TestAuthAllowedOrigins(t *testing.T) {
	t.Run("development defaults to the Angular dev server only", func(t *testing.T) {
		cfg, err := Load(env(bareEnv()))
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.AuthAllowedOrigins) != 1 || cfg.AuthAllowedOrigins[0] != "http://localhost:4200" {
			t.Fatalf("origins = %v", cfg.AuthAllowedOrigins)
		}
	})
	t.Run("an explicit list replaces the default", func(t *testing.T) {
		m := bareEnv()
		m["AUTH_ALLOWED_ORIGINS"] = "https://a.example.edu, https://b.example.edu"
		cfg, err := Load(env(m))
		if err != nil || len(cfg.AuthAllowedOrigins) != 2 || cfg.AuthAllowedOrigins[1] != "https://b.example.edu" {
			t.Fatalf("origins = %v err=%v", cfg.AuthAllowedOrigins, err)
		}
	})
	for _, bad := range []string{"*", "https://x.edu/", "https://x.edu/path", "app.example.edu", "https://u:p@x.edu", "null"} {
		t.Run("rejects "+bad, func(t *testing.T) {
			m := bareEnv()
			m["AUTH_ALLOWED_ORIGINS"] = bad
			if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "AUTH_ALLOWED_ORIGINS") {
				t.Fatalf("err = %v", err)
			}
		})
	}
	t.Run("an unknown environment never receives the development default (it does not start at all)", func(t *testing.T) {
		m := bareEnv()
		m["APP_ENV"] = "staging"
		if _, err := Load(env(m)); err == nil {
			t.Fatal("staging is not a supported APP_ENV")
		}
	})
}

func TestProductionAuthSafety(t *testing.T) {
	if _, err := Load(env(prodEnv())); err != nil {
		t.Fatalf("a correct production configuration must load: %v", err)
	}
	cases := map[string]struct {
		mutate func(map[string]string)
		want   string
	}{
		"missing origins":   {func(m map[string]string) { delete(m, "AUTH_ALLOWED_ORIGINS") }, "AUTH_ALLOWED_ORIGINS is required"},
		"plain http origin": {func(m map[string]string) { m["AUTH_ALLOWED_ORIGINS"] = "http://app.example.edu" }, "must be https"},
		"localhost origin":  {func(m map[string]string) { m["AUTH_ALLOWED_ORIGINS"] = "http://localhost:4200" }, "must be https"},
		"one bad origin among good ones": {func(m map[string]string) {
			m["AUTH_ALLOWED_ORIGINS"] = "https://app.example.edu,http://evil.example.edu"
		}, "must be https"},
		"insecure cookie switch": {func(m map[string]string) { m["AUTH_COOKIE_INSECURE_DEV"] = "true" }, "AUTH_COOKIE_INSECURE_DEV is only allowed"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := prodEnv()
			tc.mutate(m)
			if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestInsecureCookieSwitchIsDevelopmentOnly(t *testing.T) {
	set := func(appEnv string) (Config, error) {
		m := bareEnv()
		if appEnv != "" {
			m["APP_ENV"] = appEnv
		}
		m["AUTH_COOKIE_INSECURE_DEV"] = "true"
		return Load(env(m))
	}
	for _, e := range []string{"", "development"} {
		cfg, err := set(e)
		if err != nil || !cfg.AuthCookieInsecureDev {
			t.Fatalf("APP_ENV=%q: err=%v flag=%v", e, err, cfg.AuthCookieInsecureDev)
		}
	}
	for _, e := range []string{"production", "staging", "test", "Production"} {
		if _, err := set(e); err == nil || !strings.Contains(err.Error(), "AUTH_COOKIE_INSECURE_DEV") {
			t.Fatalf("APP_ENV=%q must reject the switch, err=%v", e, err)
		}
	}
	cfg, err := Load(env(bareEnv()))
	if err != nil || cfg.AuthCookieInsecureDev {
		t.Fatalf("the secure cookie must be the default: %v %v", cfg.AuthCookieInsecureDev, err)
	}
	m := bareEnv()
	m["AUTH_COOKIE_INSECURE_DEV"] = "maybe"
	if _, err := Load(env(m)); err == nil {
		t.Fatal("a non-boolean value must be rejected")
	}
}

func TestAppEnvIsStrict(t *testing.T) {
	load := func(appEnv string, set bool, extra map[string]string) (Config, error) {
		m := bareEnv()
		if set {
			m["APP_ENV"] = appEnv
		}
		for k, v := range extra {
			m[k] = v
		}
		return Load(env(m))
	}
	t.Run("the two supported values load", func(t *testing.T) {
		if cfg, err := load("development", true, nil); err != nil || cfg.Env != "development" {
			t.Fatalf("development: %v %q", err, cfg.Env)
		}
		if cfg, err := Load(env(prodEnv())); err != nil || cfg.Env != "production" {
			t.Fatalf("production: %v %q", err, cfg.Env)
		}
	})
	t.Run("unset or blank means development, the documented default", func(t *testing.T) {
		for _, c := range []struct {
			v   string
			set bool
		}{{"", false}, {"", true}, {"   ", true}} {
			cfg, err := load(c.v, c.set, nil)
			if err != nil || cfg.Env != "development" {
				t.Errorf("APP_ENV=%q (set=%v): err=%v env=%q", c.v, c.set, err, cfg.Env)
			}
		}
	})
	t.Run("anything else stops the process and is never converted", func(t *testing.T) {
		for _, v := range []string{"Production", "PRODUCTION", "prod", "prd", "Development", "dev", "staging", "test", "testing", "production;", "live", "1", "true", "none"} {
			if _, err := load(v, true, nil); err == nil || !strings.Contains(err.Error(), "APP_ENV must be exactly") {
				t.Errorf("APP_ENV=%q must be rejected, got %v", v, err)
			}
		}
	})
	t.Run("a mistyped production cannot skip the production controls", func(t *testing.T) {
		for _, v := range []string{"Production", "prod"} {
			m := prodEnv()
			m["APP_ENV"] = v
			delete(m, "AUTH_ALLOWED_ORIGINS")
			m["ALLOWED_NETWORKS"] = ""
			m["ATTENDANCE_ALLOW_ANY_NETWORK"] = "true"
			m["AUTH_COOKIE_INSECURE_DEV"] = "true"
			if _, err := Load(env(m)); err == nil {
				t.Fatalf("APP_ENV=%q with insecure settings loaded", v)
			}
		}
	})
	t.Run("the insecure cookie switch needs exactly development", func(t *testing.T) {
		for _, v := range []string{"production", "Production", "prod", "staging", "test"} {
			if _, err := load(v, true, map[string]string{"AUTH_COOKIE_INSECURE_DEV": "true"}); err == nil {
				t.Errorf("APP_ENV=%q accepted AUTH_COOKIE_INSECURE_DEV", v)
			}
		}
		if _, err := load("development", true, map[string]string{"AUTH_COOKIE_INSECURE_DEV": "true"}); err != nil {
			t.Errorf("development must accept it: %v", err)
		}
		if _, err := load("", false, map[string]string{"AUTH_COOKIE_INSECURE_DEV": "true"}); err != nil {
			t.Errorf("the default environment is development and must accept it: %v", err)
		}
	})
}
