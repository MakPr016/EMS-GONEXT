package maintenance

import (
	"strings"
	"testing"
	"time"
)

func TestBypassToken(t *testing.T) {
	secret := strings.Repeat("s", 32)
	now := time.Now()
	tok, id, exp := MintBypass(secret, 30*time.Minute, now)
	if id == "" || !exp.After(now) {
		t.Fatal("bad mint result")
	}
	if !VerifyBypass(secret, tok, now) {
		t.Fatal("fresh token must verify")
	}
	if VerifyBypass(secret, tok, now.Add(31*time.Minute)) {
		t.Fatal("expired token must fail")
	}
	if VerifyBypass(strings.Repeat("x", 32), tok, now) {
		t.Fatal("wrong secret must fail")
	}
	// Forge: flip a byte of the payload, keep the MAC.
	forged := []byte(tok)
	forged[6] ^= 1
	if VerifyBypass(secret, string(forged), now) {
		t.Fatal("tampered token must fail")
	}
	for _, bad := range []string{"", "mb1.", "mb1.a.b", "xx" + tok} {
		if VerifyBypass(secret, bad, now) {
			t.Fatalf("malformed %q must fail", bad)
		}
	}
}
