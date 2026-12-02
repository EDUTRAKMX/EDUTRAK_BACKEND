package config

import (
	"strings"
	"testing"
)

func TestSecurityConfig(t *testing.T) {
	prod := func() map[string]string {
		m := validEnv()
		m["APP_ENV"] = "production"
		m["ALLOWED_NETWORKS"] = "192.0.2.0/24"
		m["STORAGE_DIR"] = absStorageDir()
		return m
	}
	cases := []struct {
		name string
		mut  func(map[string]string)
		want string
	}{
		{"production without key fails", func(m map[string]string) { delete(m, "DATA_ENCRYPTION_KEY") }, "DATA_ENCRYPTION_KEY is required"},
		{"short key fails", func(m map[string]string) { m["DATA_ENCRYPTION_KEY"] = "c2hvcnQ=" }, "exactly 32 bytes"},
		{"non base64 key fails", func(m map[string]string) { m["DATA_ENCRYPTION_KEY"] = "***" }, "Base64"},
		{"unknown MFA role", func(m map[string]string) { m["MFA_REQUIRED_ROLES"] = "DIRECTOR,BOSS" }, "unknown role"},
		{"MFA roles load", func(m map[string]string) { m["MFA_REQUIRED_ROLES"] = "director, admin" }, ""},
		{"SMTP without from", func(m map[string]string) { m["SMTP_HOST"] = "smtp.example.edu" }, "SMTP_FROM"},
		{"SMTP tls none refused in production", func(m map[string]string) {
			m["SMTP_HOST"], m["SMTP_FROM"], m["SMTP_TLS"] = "smtp.example.edu", "no-reply@example.edu", "none"
		}, "SMTP_TLS=none"},
		{"SMTP ok", func(m map[string]string) { m["SMTP_HOST"], m["SMTP_FROM"] = "smtp.example.edu", "no-reply@example.edu" }, ""},
		{"twilio incomplete", func(m map[string]string) { m["TWILIO_ACCOUNT_SID"] = "ACxxxxxxxx" }, "TWILIO_AUTH_TOKEN"},
		{"twilio ok", func(m map[string]string) {
			m["TWILIO_ACCOUNT_SID"], m["TWILIO_AUTH_TOKEN"], m["TWILIO_FROM"] = "ACxxxxxxxx", "token", "+15005550006"
		}, ""},
		{"dev console refused in production", func(m map[string]string) { m["RECOVERY_DEV_CONSOLE"] = "true" }, "RECOVERY_DEV_CONSOLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := prod()
			c.mut(m)
			_, err := Load(env(m))
			if c.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
	t.Run("development console allowed", func(t *testing.T) {
		m := validEnv()
		m["RECOVERY_DEV_CONSOLE"] = "true"
		if _, err := Load(env(m)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("development without key still loads", func(t *testing.T) {
		m := validEnv()
		delete(m, "DATA_ENCRYPTION_KEY")
		cfg, err := Load(env(m))
		if err != nil || len(cfg.DataEncryptionKey) != 0 {
			t.Fatalf("err=%v key=%d", err, len(cfg.DataEncryptionKey))
		}
	})
}
