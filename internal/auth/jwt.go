// Package auth implements accounts, sessions and access control (plan Phase 1).
package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gonext/internal/config"
)

// Token parameters.
const (
	Issuer    = "gonext"
	Audience  = "gonext-web"
	AccessTTL = 15 * time.Minute
	leeway    = 30 * time.Second
)

// Claims of an access token. Per-event roles are never in the token; they are read from
// event_members on every management request.
type Claims struct {
	jwt.RegisteredClaims
	SID string `json:"sid"`          // session id (refresh session)
	SA  bool   `json:"sa,omitempty"` // super-admin at issue time (re-checked against the DB)
	TV  int    `json:"tv"`           // users.tokenVersion at issue time
}

// SignAccess signs claims with the first key (kid header set).
func SignAccess(keys []config.SigningKey, userID, sessionID string, sa bool, tv int, now time.Time) (string, error) {
	if len(keys) == 0 {
		return "", errors.New("no signing keys")
	}
	c := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    Issuer,
			Subject:   userID,
			Audience:  jwt.ClaimStrings{Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-leeway)),
			ExpiresAt: jwt.NewNumericDate(now.Add(AccessTTL)),
		},
		SID: sessionID, SA: sa, TV: tv,
	}
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	t.Header["kid"] = keys[0].ID
	return t.SignedString(keys[0].Secret)
}

// ParseAccess verifies an access token: HS256 only, known kid, issuer, audience, expiry.
func ParseAccess(keys []config.SigningKey, token string, now time.Time) (*Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		for _, k := range keys {
			if k.ID == kid {
				return k.Secret, nil
			}
		}
		return nil, fmt.Errorf("unknown kid %q", kid)
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(Issuer),
		jwt.WithAudience(Audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(leeway),
		jwt.WithTimeFunc(func() time.Time { return now }),
	)
	if err != nil {
		return nil, err
	}
	if c.Subject == "" || c.SID == "" {
		return nil, errors.New("token missing sub or sid")
	}
	return &c, nil
}
