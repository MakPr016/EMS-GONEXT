package tickets

import (
	"strings"
	"testing"

	"gonext/internal/config"
)

var testKeys = []config.SigningKey{
	{ID: "q2", Secret: []byte("new-key-0123456789abcdef0123456789abcdef")},
	{ID: "q1", Secret: []byte("old-key-0123456789abcdef0123456789abcdef")},
}

func TestQRSignAndVerify(t *testing.T) {
	p := SignQR(testKeys, "T0123456789AB", "secret-a")
	if !strings.HasPrefix(p, "GN1.q2.T0123456789AB.") || len(p) > 50 {
		t.Fatalf("payload %q", p)
	}
	s, ok := ParseScan(p)
	if !ok || s.Manual || s.TicketNo != "T0123456789AB" || !s.Valid(testKeys, "secret-a") {
		t.Fatalf("own payload rejected: %+v %v", s, ok)
	}
	// The per-ticket secret matters: a reissued ticket's old code stops working.
	if s.Valid(testKeys, "secret-b") {
		t.Fatal("verified against the wrong ticket secret")
	}
	// Rotation: a code signed with the old key still verifies while that key is configured.
	old := SignQR(testKeys[1:], "T0123456789AB", "secret-a")
	if s, ok := ParseScan(old); !ok || !s.Valid(testKeys, "secret-a") {
		t.Fatal("old-key code rejected after rotation")
	}
	if s, _ := ParseScan(old); s.Valid(testKeys[:1], "secret-a") {
		t.Fatal("code verified with a key that is no longer configured")
	}
	// Tampering: another ticket number under the same signature, or a changed signature.
	forged := strings.Replace(p, "T0123456789AB", "T0123456789AC", 1)
	if s, ok := ParseScan(forged); ok && s.Valid(testKeys, "secret-a") {
		t.Fatal("forged ticket number verified")
	}
	sig := p[len(p)-22:]
	flipped := p[:len(p)-22] + strings.Repeat("A", 22)
	if sig != strings.Repeat("A", 22) {
		if s, ok := ParseScan(flipped); ok && s.Valid(testKeys, "secret-a") {
			t.Fatal("forged signature verified")
		}
	}
}

func TestParseScan(t *testing.T) {
	for _, in := range []string{" t0123 4567 89ab ", "T0123456789AB"} {
		s, ok := ParseScan(in)
		if !ok || !s.Manual || s.TicketNo != "T0123456789AB" {
			t.Fatalf("%q: %+v %v", in, s, ok)
		}
		if s.Valid(testKeys, "x") {
			t.Fatal("a typed number has no signature to be valid")
		}
	}
	for _, in := range []string{"", "hello", "GN1.q1.T0123456789AB", "GN1.q1.TBAD.AAAAAAAAAAAAAAAAAAAAAA",
		"GN2.q1.T0123456789AB.AAAAAAAAAAAAAAAAAAAAAA", "GN1.q 1.T0123456789AB.AAAAAAAAAAAAAAAAAAAAAA", "https://evil.example/T0123456789AB"} {
		if _, ok := ParseScan(in); ok {
			t.Fatalf("accepted %q", in)
		}
	}
}
