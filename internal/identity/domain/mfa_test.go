package domain

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B vectors (SHA-1, secret "12345678901234567890"); the RFC prints 8 digits, we use the
// last 6, as every authenticator app does.
func TestTOTPRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}, {2000000000, "279037"},
	}
	for _, c := range cases {
		if got := TOTPCode(secret, TOTPStep(time.Unix(c.unix, 0))); got != c.want {
			t.Errorf("t=%d: got %s want %s", c.unix, got, c.want)
		}
	}
}

func TestMatchTOTPWindowAndShape(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1111111109, 0)
	cur := TOTPStep(now)
	for _, d := range []int64{-1, 0, 1} {
		step, ok := MatchTOTP(secret, TOTPCode(secret, cur+d), now)
		if !ok || step != cur+d {
			t.Errorf("offset %d must be accepted, got step=%d ok=%v", d, step, ok)
		}
	}
	for _, d := range []int64{-2, 2, 10} {
		if _, ok := MatchTOTP(secret, TOTPCode(secret, cur+d), now); ok {
			t.Errorf("offset %d must be rejected", d)
		}
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12 456"} {
		if _, ok := MatchTOTP(secret, bad, now); ok {
			t.Errorf("%q must be rejected", bad)
		}
	}
	if !IsTOTPShape(" 123456 ") || IsTOTPShape("12345a") {
		t.Error("IsTOTPShape")
	}
}

func TestOTPAuthURI(t *testing.T) {
	uri := OTPAuthURI("20230001@uttcampus.edu.mx", []byte("12345678901234567890"))
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("bad uri %q: %v", uri, err)
	}
	q := u.Query()
	if q.Get("issuer") != "EDUTRAK" || q.Get("digits") != "6" || q.Get("period") != "30" || q.Get("algorithm") != "SHA1" ||
		q.Get("secret") != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Fatalf("unexpected query: %v", q)
	}
	if !strings.Contains(u.Path, "EDUTRAK:20230001@uttcampus.edu.mx") {
		t.Fatalf("label %q", u.Path)
	}
}

func TestBackupCodes(t *testing.T) {
	codes, err := NewBackupCodes(BackupCodeN)
	if err != nil || len(codes) != 10 {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range codes {
		n := NormalizeBackupCode(c)
		if len(c) != 19 || !IsBackupCodeShape(n) || IsTOTPShape(c) {
			t.Fatalf("bad code %q", c)
		}
		if seen[c] {
			t.Fatal("duplicate backup code")
		}
		seen[c] = true
		if NormalizeBackupCode(strings.ToUpper(c)) != n || NormalizeBackupCode(" "+strings.ReplaceAll(c, "-", " ")+" ") != n {
			t.Fatalf("normalization must ignore case and separators for %q", c)
		}
		if HashBackupCode(n) == n || len(HashBackupCode(n)) != 64 {
			t.Fatal("hash must not be the code")
		}
	}
	if HashBackupCode("aaaaaaaaaaaaaaaa") == HashBackupCode("aaaaaaaaaaaaaaab") {
		t.Fatal("hashes collide")
	}
}

func TestChallengeUsable(t *testing.T) {
	now := time.Now()
	c := &MFAChallenge{ExpiresAt: now.Add(time.Minute)}
	if !c.Usable(now) {
		t.Fatal("fresh challenge")
	}
	c.Attempts = MFAMaxAttempts
	if c.Usable(now) {
		t.Fatal("exhausted")
	}
	c.Attempts = 0
	if c.Usable(now.Add(2 * time.Minute)) {
		t.Fatal("expired")
	}
	used := now
	c.ConsumedAt = &used
	if c.Usable(now) {
		t.Fatal("consumed")
	}
}
