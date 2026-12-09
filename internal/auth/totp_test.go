package auth

import (
	"encoding/base32"
	"testing"
	"time"
)

// RFC 6238 Appendix B, SHA-1 seed "12345678901234567890".
func TestTOTPRFCVectors(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	vectors := map[int64]string{59: "94287082", 1111111109: "07081804", 1234567890: "89005924", 2000000000: "69279037"}
	for ts, want := range vectors {
		got, err := TOTPCode(secret, ts/30, 8)
		if err != nil || got != want {
			t.Errorf("t=%d: got %s want %s (%v)", ts, got, want, err)
		}
	}
}

func TestVerifyTOTPWindowAndReplay(t *testing.T) {
	secret := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	step := TOTPStep(now)
	code, _ := TOTPCode(secret, step, 6)
	got, ok := VerifyTOTP(secret, code, now, 0)
	if !ok || got != step {
		t.Fatal("current code must verify")
	}
	if _, ok := VerifyTOTP(secret, code, now, step); ok {
		t.Fatal("same step must be rejected once used (replay)")
	}
	prev, _ := TOTPCode(secret, step-1, 6)
	if _, ok := VerifyTOTP(secret, prev, now, 0); !ok {
		t.Fatal("previous step must be accepted (clock skew)")
	}
	old, _ := TOTPCode(secret, step-2, 6)
	if _, ok := VerifyTOTP(secret, old, now, 0); ok {
		t.Fatal("two steps old must be rejected")
	}
	if _, ok := VerifyTOTP(secret, "12345", now, 0); ok {
		t.Fatal("wrong length must be rejected")
	}
}

func TestRecoveryCodes(t *testing.T) {
	plain, hashes := NewRecoveryCodes(10)
	if len(plain) != 10 || len(hashes) != 10 || len(plain[0]) != 11 {
		t.Fatal("bad recovery codes")
	}
	if HashRecoveryCode(plain[0]) != hashes[0] || HashRecoveryCode(" "+toLower(plain[0])+" ") != hashes[0] {
		t.Fatal("hash must normalise case and spacing")
	}
}

func toLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
