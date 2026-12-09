package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gonext/internal/config"
)

var (
	k1 = config.SigningKey{ID: "k1", Secret: []byte(strings.Repeat("a", 32))}
	k2 = config.SigningKey{ID: "k2", Secret: []byte(strings.Repeat("b", 32))}
)

func TestAccessTokenRoundTripAndRotation(t *testing.T) {
	now := time.Now()
	tok, err := SignAccess([]config.SigningKey{k1}, "u1", "s1", true, 3, now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseAccess([]config.SigningKey{k1}, tok, now)
	if err != nil || c.Subject != "u1" || c.SID != "s1" || !c.SA || c.TV != 3 {
		t.Fatalf("round trip: %+v %v", c, err)
	}
	// Rotation: k2 prepended signs new tokens; old k1 tokens still verify.
	if _, err := ParseAccess([]config.SigningKey{k2, k1}, tok, now); err != nil {
		t.Fatalf("old kid must verify after rotation: %v", err)
	}
	// Key removed: old token rejected.
	if _, err := ParseAccess([]config.SigningKey{k2}, tok, now); err == nil {
		t.Fatal("removed kid must not verify")
	}
	if _, err := ParseAccess([]config.SigningKey{k1}, tok, now.Add(AccessTTL+time.Minute)); err == nil {
		t.Fatal("expired token must fail")
	}
}

func TestAccessTokenRejectsAttacks(t *testing.T) {
	now := time.Now()
	keys := []config.SigningKey{k1}
	base := Claims{
		RegisteredClaims: jwt.RegisteredClaims{Issuer: Issuer, Subject: "u1", Audience: jwt.ClaimStrings{Audience},
			IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute))},
		SID: "s1",
	}
	sign := func(m jwt.SigningMethod, key any, c Claims, kid string) string {
		tk := jwt.NewWithClaims(m, c)
		tk.Header["kid"] = kid
		s, err := tk.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	// alg=none
	none := sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, base, "k1")
	// RS256 with an attacker key
	rk, _ := rsa.GenerateKey(rand.Reader, 2048)
	rs := sign(jwt.SigningMethodRS256, rk, base, "k1")
	// HS512 with the right secret (alg pinning)
	hs512 := sign(jwt.SigningMethodHS512, k1.Secret, base, "k1")
	wrongIss := base
	wrongIss.Issuer = "evil"
	wrongAud := base
	wrongAud.Audience = jwt.ClaimStrings{"other"}
	noExp := base
	noExp.ExpiresAt = nil
	cases := map[string]string{
		"alg none":       none,
		"rs256":          rs,
		"hs512":          hs512,
		"wrong issuer":   sign(jwt.SigningMethodHS256, k1.Secret, wrongIss, "k1"),
		"wrong audience": sign(jwt.SigningMethodHS256, k1.Secret, wrongAud, "k1"),
		"no expiry":      sign(jwt.SigningMethodHS256, k1.Secret, noExp, "k1"),
		"unknown kid":    sign(jwt.SigningMethodHS256, k1.Secret, base, "zz"),
		"bad signature":  sign(jwt.SigningMethodHS256, []byte(strings.Repeat("x", 32)), base, "k1"),
	}
	for name, tok := range cases {
		if _, err := ParseAccess(keys, tok, now); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
	if _, err := ParseAccess(keys, sign(jwt.SigningMethodHS256, k1.Secret, base, "k1"), now); err != nil {
		t.Fatalf("control token must verify: %v", err)
	}
}
