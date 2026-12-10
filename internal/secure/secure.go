// Package secure holds small cryptographic helpers shared across the app.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

// RandomBytes returns n bytes from crypto/rand.
func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Errorf("crypto/rand: %w", err)) // unrecoverable on a healthy OS
	}
	return b
}

// RandomToken returns n random bytes encoded as unpadded base64url.
func RandomToken(n int) string { return base64.RawURLEncoding.EncodeToString(RandomBytes(n)) }

// SHA256Hex returns the hex SHA-256 of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Equal compares two strings in constant time (length leaks, content does not).
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// HMACSHA256 returns HMAC-SHA256(key, msg).
func HMACSHA256(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return m.Sum(nil)
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// RandomCrockford returns n random characters of Crockford base32 (used for ticket numbers).
func RandomCrockford(n int) string {
	out := make([]byte, n)
	buf := RandomBytes(n)
	for i := range out {
		out[i] = crockford[buf[i]&31] // 256 is a multiple of 32: no modulo bias
	}
	return string(out)
}

// Sealer encrypts small secrets at rest with AES-256-GCM (DATA_ENC_KEY).
type Sealer struct{ aead cipher.AEAD }

// NewSealer builds a Sealer from a base64-encoded 32-byte key.
func NewSealer(b64Key string) (*Sealer, error) {
	key, err := base64.StdEncoding.DecodeString(b64Key)
	if err != nil || len(key) != 32 {
		return nil, errors.New("DATA_ENC_KEY must be 32 bytes, base64-encoded")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal encrypts plaintext; aad binds the ciphertext to its context (e.g. a document id).
func (s *Sealer) Seal(plaintext, aad []byte) string {
	nonce := RandomBytes(s.aead.NonceSize())
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nonce, nonce, plaintext, aad))
}

// Open decrypts a value produced by Seal with the same aad.
func (s *Sealer) Open(sealed string, aad []byte) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return nil, errors.New("sealed value malformed")
	}
	n := s.aead.NonceSize()
	return s.aead.Open(nil, raw[:n], raw[n:], aad)
}
