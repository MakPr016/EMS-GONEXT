package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
)

// SigningKey is one entry of a `kid:secret` key list.
type SigningKey struct {
	ID     string
	Secret []byte
}

// Auth is the configuration for authentication and email (Phase 1).
type Auth struct {
	// JWTKeys: the first key signs; every key verifies (rotation by prepending a new key).
	JWTKeys []SigningKey
	// DataEncKey is the base64 AES-256 key for secrets at rest (TOTP secrets, refresh successors).
	DataEncKey string

	MailProvider        string // console | resend | smtp
	MailFrom            string
	MailAPIKey          string // resend
	SMTPAddr            string // host:port (smtp)
	SMTPUser            string
	SMTPPass            string
	MailMaxPerMinute    int
	ConsentVersion      string
	SuperAdminNeedsTOTP bool
}

var (
	authOnce sync.Once
	auth     *Auth
	authErr  error
)

// LoadAuth returns the validated auth configuration.
func LoadAuth() (*Auth, error) {
	authOnce.Do(func() { auth, authErr = parseAuth(os.Getenv) })
	return auth, authErr
}

// ParseKeyList parses "kid1:secret1,kid2:secret2". Secrets must be at least 32 bytes.
func ParseKeyList(name, raw string) ([]SigningKey, error) {
	var out []SigningKey
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kid, secret, ok := strings.Cut(part, ":")
		if !ok || kid == "" || secret == "" {
			return nil, fmt.Errorf("%s: entries must be kid:secret", name)
		}
		if len(secret) < 32 {
			return nil, fmt.Errorf("%s: secret for kid %q must be at least 32 characters", name, kid)
		}
		if seen[kid] {
			return nil, fmt.Errorf("%s: duplicate kid %q", name, kid)
		}
		seen[kid] = true
		out = append(out, SigningKey{ID: kid, Secret: []byte(secret)})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s is required", name)
	}
	return out, nil
}

func parseAuth(get Getenv) (*Auth, error) {
	var errs []error
	a := &Auth{
		DataEncKey:          strings.TrimSpace(get("DATA_ENC_KEY")),
		MailProvider:        strings.TrimSpace(get("MAIL_PROVIDER")),
		MailFrom:            strings.TrimSpace(get("MAIL_FROM")),
		MailAPIKey:          strings.TrimSpace(get("MAIL_API_KEY")),
		SMTPAddr:            strings.TrimSpace(get("SMTP_ADDR")),
		SMTPUser:            strings.TrimSpace(get("SMTP_USER")),
		SMTPPass:            get("SMTP_PASS"),
		ConsentVersion:      strings.TrimSpace(get("CONSENT_VERSION")),
		SuperAdminNeedsTOTP: true,
	}
	keys, err := ParseKeyList("JWT_ACCESS_SECRETS", get("JWT_ACCESS_SECRETS"))
	if err != nil {
		errs = append(errs, err)
	}
	a.JWTKeys = keys

	if k, err := base64.StdEncoding.DecodeString(a.DataEncKey); err != nil || len(k) != 32 {
		errs = append(errs, errors.New("DATA_ENC_KEY must be 32 random bytes, base64-encoded (openssl rand -base64 32)"))
	}
	switch a.MailProvider {
	case "console":
	case "resend":
		if a.MailAPIKey == "" {
			errs = append(errs, errors.New("MAIL_API_KEY is required for MAIL_PROVIDER=resend"))
		}
	case "smtp":
		if a.SMTPAddr == "" {
			errs = append(errs, errors.New("SMTP_ADDR is required for MAIL_PROVIDER=smtp"))
		}
	case "":
		errs = append(errs, errors.New("MAIL_PROVIDER is required (console|resend|smtp)"))
	default:
		errs = append(errs, fmt.Errorf("MAIL_PROVIDER %q is not supported (console|resend|smtp; use smtp for SES)", a.MailProvider))
	}
	if a.MailFrom == "" {
		errs = append(errs, errors.New("MAIL_FROM is required"))
	}
	a.MailMaxPerMinute = 300
	if v := strings.TrimSpace(get("MAIL_MAX_PER_MINUTE")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			errs = append(errs, errors.New("MAIL_MAX_PER_MINUTE must be a positive integer"))
		} else {
			a.MailMaxPerMinute = n
		}
	}
	if a.ConsentVersion == "" {
		a.ConsentVersion = "2026-12"
	}
	if strings.TrimSpace(get("APP_ENV")) == "production" && a.MailProvider == "console" {
		errs = append(errs, errors.New("MAIL_PROVIDER=console is not allowed in production"))
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid auth configuration: %w", errors.Join(errs...))
	}
	return a, nil
}
