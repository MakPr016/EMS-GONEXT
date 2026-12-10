package auth

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gonext/internal/secure"
)

// TOTP parameters (RFC 6238 defaults understood by every authenticator app).
const (
	totpPeriod = 30
	totpDigits = 6
	totpSkew   = 1 // accept the previous and next step for clock drift
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random 160-bit secret, base32-encoded.
func NewTOTPSecret() string { return b32.EncodeToString(secure.RandomBytes(20)) }

// TOTPStep returns the time step for t.
func TOTPStep(t time.Time) int64 { return t.Unix() / totpPeriod }

// TOTPCode computes the code for a step (RFC 4226 dynamic truncation, SHA-1).
func TOTPCode(secret string, step int64, digits int) (string, error) {
	key, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", err
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, v%mod), nil
}

// VerifyTOTP checks code within ±1 step and returns the matched step. Steps at or before
// lastStep are rejected (replay protection); the caller must persist the returned step
// atomically (see consumeTOTPStep).
func VerifyTOTP(secret, code string, now time.Time, lastStep int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != totpDigits {
		return 0, false
	}
	cur := TOTPStep(now)
	for d := -totpSkew; d <= totpSkew; d++ {
		step := cur + int64(d)
		if step <= lastStep {
			continue
		}
		want, err := TOTPCode(secret, step, totpDigits)
		if err != nil {
			return 0, false
		}
		if secure.Equal(want, code) {
			return step, true
		}
	}
	return 0, false
}

// OTPAuthURL builds the otpauth:// URI for authenticator apps.
func OTPAuthURL(issuer, account, secret string) string {
	v := url.Values{}
	v.Set("secret", secret)
	v.Set("issuer", issuer)
	v.Set("algorithm", "SHA1")
	v.Set("digits", fmt.Sprint(totpDigits))
	v.Set("period", fmt.Sprint(totpPeriod))
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + v.Encode()
}

// NewRecoveryCodes returns n one-time codes (XXXXX-XXXXX) and their storage hashes.
func NewRecoveryCodes(n int) (plain, hashes []string) {
	for i := 0; i < n; i++ {
		raw := secure.RandomCrockford(10)
		plain = append(plain, raw[:5]+"-"+raw[5:])
		hashes = append(hashes, HashRecoveryCode(raw))
	}
	return plain, hashes
}

// HashRecoveryCode normalises (case, dashes, spaces) and hashes a recovery code.
func HashRecoveryCode(code string) string {
	c := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	return secure.SHA256Hex("rc:" + c)
}
