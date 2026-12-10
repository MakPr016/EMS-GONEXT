package csp

import (
	"strings"
	"testing"
)

func TestDynamicPolicy(t *testing.T) {
	p := Policy(Options{Nonce: "abc", HTTPS: true})
	for _, want := range []string{
		"script-src 'self' https://sdk.cashfree.com 'nonce-abc' 'strict-dynamic'",
		"object-src 'none'", "base-uri 'none'", "frame-ancestors 'none'",
		"form-action 'self' https://sandbox.cashfree.com https://api.cashfree.com",
		"upgrade-insecure-requests",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("policy missing %q:\n%s", want, p)
		}
	}
	for _, bad := range []string{"unsafe-inline' 'nonce", "'unsafe-eval'", "challenges.cloudflare.com"} {
		if strings.Contains(p, bad) {
			t.Errorf("policy must not contain %q:\n%s", bad, p)
		}
	}
	// 'unsafe-inline' only appears for styles.
	if strings.Count(p, "'unsafe-inline'") != 1 || !strings.Contains(p, "style-src 'self' 'unsafe-inline'") {
		t.Errorf("unexpected unsafe-inline:\n%s", p)
	}
}

func TestPublicPolicyAndOptions(t *testing.T) {
	p := Policy(Options{Dev: true, Turnstile: true})
	if !strings.Contains(p, "script-src 'self' https://sdk.cashfree.com https://challenges.cloudflare.com 'unsafe-inline' 'unsafe-eval'") {
		t.Errorf("public dev policy: %s", p)
	}
	if !strings.Contains(p, "frame-src https://sdk.cashfree.com https://sandbox.cashfree.com https://api.cashfree.com https://challenges.cloudflare.com") {
		t.Errorf("turnstile frame: %s", p)
	}
	if strings.Contains(p, "upgrade-insecure-requests") || strings.Contains(p, "nonce") {
		t.Errorf("unexpected: %s", p)
	}
}

func TestNonceUnique(t *testing.T) {
	a, b := Nonce(), Nonce()
	if a == b || len(a) != 24 {
		t.Fatalf("nonces %q %q", a, b)
	}
}
