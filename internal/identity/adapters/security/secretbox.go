package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

// SecretBox encrypts small secrets with AES-256-GCM (random 96-bit nonce per message, a version byte in
// front so the scheme can change) and derives a separate HMAC key for server-side code hashing. The master
// key comes from the environment (DATA_ENCRYPTION_KEY) and is never stored with the data.
type SecretBox struct {
	aead   cipher.AEAD
	macKey []byte
}

const secretBoxVersion byte = 1

// KeyLen is the required key size in bytes.
const KeyLen = 32

// ParseKey decodes a Base64 (std or URL, padded or not) 32-byte key.
func ParseKey(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) != KeyLen {
				return nil, fmt.Errorf("key must decode to exactly %d bytes (got %d)", KeyLen, len(b))
			}
			return b, nil
		}
	}
	return nil, errors.New("key must be Base64 (generate one with: openssl rand -base64 32)")
}

func NewSecretBox(key []byte) (*SecretBox, error) {
	if len(key) != KeyLen {
		return nil, fmt.Errorf("secret box key must be %d bytes", KeyLen)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte("edutrak/mac-key/v1"))
	return &SecretBox{aead: aead, macKey: h.Sum(nil)}, nil
}

func (b *SecretBox) Seal(plain []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("nonce: %w", err)
	}
	out := append([]byte{secretBoxVersion}, nonce...)
	return b.aead.Seal(out, nonce, plain, []byte{secretBoxVersion}), nil
}

func (b *SecretBox) Open(sealed []byte) ([]byte, error) {
	ns := b.aead.NonceSize()
	if len(sealed) < 1+ns+b.aead.Overhead() || sealed[0] != secretBoxVersion {
		return nil, errors.New("secret box: malformed ciphertext")
	}
	plain, err := b.aead.Open(nil, sealed[1:1+ns], sealed[1+ns:], sealed[:1])
	if err != nil {
		return nil, errors.New("secret box: decryption failed (wrong key or corrupted data)")
	}
	return plain, nil
}

// MAC is HMAC-SHA256(macKey, purpose || 0x00 || data) in hex.
func (b *SecretBox) MAC(purpose, data string) string {
	h := hmac.New(sha256.New, b.macKey)
	h.Write([]byte(purpose))
	h.Write([]byte{0})
	h.Write([]byte(data))
	return hex.EncodeToString(h.Sum(nil))
}
