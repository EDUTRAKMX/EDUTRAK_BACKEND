package domain

import (
	"strings"
	"testing"
	"time"
)

func TestPhoneValidation(t *testing.T) {
	for _, ok := range []string{"+5215512345678", "+14155552671"} {
		if ValidatePhone(ok) != nil {
			t.Errorf("%s should be valid", ok)
		}
	}
	for _, bad := range []string{"5512345678", "+0123456789", "+52 55", "+521551234567890123", "", "+52abc"} {
		if ValidatePhone(bad) == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
	if NormalizePhone(" +52 (55) 1234-5678 ") != "+525512345678" {
		t.Error("normalize")
	}
	if PhoneHint("+525512345678") != "•••• 78" || EmailHint("20230001@uttcampus.edu.mx") != "2***@uttcampus.edu.mx" {
		t.Error("hints must not reveal full contact data")
	}
}

func TestNumericCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		c, err := NewNumericCode(RecoveryCodeDigits)
		if err != nil || len(c) != 8 || strings.Trim(c, "0123456789") != "" {
			t.Fatalf("bad code %q %v", c, err)
		}
		seen[c] = true
	}
	if len(seen) < 45 {
		t.Fatal("codes are not random enough")
	}
}

func TestAnswerNormalization(t *testing.T) {
	if NormalizeAnswer("  El   Principito ") != "el principito" {
		t.Fatal("normalize")
	}
	if ValidateSecretAnswer("abc") == nil || ValidateSecretAnswer("     ab    ") == nil || ValidateSecretAnswer("el principito") != nil {
		t.Fatal("answer length rule")
	}
	if _, ok := FindSecretQuestion("FIRST_BOOK"); !ok {
		t.Fatal("catalogue")
	}
	if _, ok := FindSecretQuestion("MOTHER_MAIDEN_NAME"); ok {
		t.Fatal("public-record questions must not exist in the catalogue")
	}
}

func TestRecoveryStages(t *testing.T) {
	now := time.Now()
	r := &RecoveryRequest{ExpiresAt: now.Add(time.Minute)}
	if !r.CodeStageOpen(now) || r.ResetStageOpen(now) {
		t.Fatal("fresh request")
	}
	r.Attempts = RecoveryMaxAttempts
	if r.CodeStageOpen(now) {
		t.Fatal("attempts exhausted")
	}
	r.Attempts = 0
	v, exp := now, now.Add(time.Minute)
	r.VerifiedAt, r.ResetExpiresAt = &v, &exp
	if r.CodeStageOpen(now) || !r.ResetStageOpen(now) || r.ResetStageOpen(now.Add(2*time.Minute)) {
		t.Fatal("reset stage")
	}
	c := now
	r.ConsumedAt = &c
	if r.ResetStageOpen(now) {
		t.Fatal("consumed")
	}
}
