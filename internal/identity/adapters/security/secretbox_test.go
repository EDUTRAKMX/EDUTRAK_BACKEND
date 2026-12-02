package security

import (
	"bytes"
	"strings"
	"testing"
)

func newBox(t *testing.T, fill byte) *SecretBox {
	t.Helper()
	b, err := NewSecretBox(bytes.Repeat([]byte{fill}, KeyLen))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSecretBoxRoundTripAndTamper(t *testing.T) {
	b := newBox(t, 7)
	plain := []byte("totp-secret-material")
	sealed, err := b.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, plain) {
		t.Fatal("ciphertext must not contain the plaintext")
	}
	again, _ := b.Seal(plain)
	if bytes.Equal(sealed, again) {
		t.Fatal("nonce must be random per message")
	}
	got, err := b.Open(sealed)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("round trip: %v", err)
	}
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 1
	if _, err := b.Open(tampered); err == nil {
		t.Fatal("tampering must be detected")
	}
	if _, err := newBox(t, 8).Open(sealed); err == nil {
		t.Fatal("wrong key must fail")
	}
	if _, err := b.Open([]byte{1, 2, 3}); err == nil {
		t.Fatal("short input must fail")
	}
}

func TestSecretBoxMAC(t *testing.T) {
	a, b := newBox(t, 1), newBox(t, 2)
	if a.MAC("p", "x") != a.MAC("p", "x") || a.MAC("p", "x") == a.MAC("q", "x") || a.MAC("p", "x") == b.MAC("p", "x") {
		t.Fatal("MAC must be deterministic, purpose-bound and key-bound")
	}
	if a.MAC("ab", "c") == a.MAC("a", "bc") {
		t.Fatal("purpose and data must be unambiguous")
	}
}

func TestParseKey(t *testing.T) {
	good := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	if k, err := ParseKey(good); err != nil || len(k) != 32 {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "c2hvcnQ=", "***", strings.Repeat("A", 100)} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
	if _, err := NewSecretBox(make([]byte, 16)); err == nil {
		t.Fatal("16-byte key must be rejected")
	}
}
