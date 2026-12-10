// Package config loads and validates the application's environment.
//
// Configuration is split into groups that are validated when first used, so a phase that has not
// yet shipped (for example payments) does not block the rest of the app from starting. Every
// group fails fast: a missing or malformed value is an error, never a silent default.
//
// Ops-only variables (MIGRATE_*, BACKUP_*, RESTORE_*, DOCTOR_*, MAINT_*) are deliberately NOT
// loaded here; the app must never require them. See internal/opsenv.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
)

// Core is the configuration every request path needs.
type Core struct {
	Env              string // "development" | "production"
	AppURL           *url.URL
	AppOrigin        string // scheme://host[:port] of AppURL, used for CSRF Origin checks
	AppVersion       string
	MongoURI         string
	MongoDB          string
	MongoMaxPool     uint64
	CronSecret       string
	RevalidateSecret string
	// RevalidateURL is where Go posts cache-revalidation requests (the TS route
	// /api/ops/revalidate). Defaults to APP_URL; set REVALIDATE_URL to an internal address when
	// the public URL is not reachable from the app host.
	RevalidateURL   string
	TrustedProxies  []netip.Prefix
	AlertWebhookURL string // optional
}

// IsProduction reports whether APP_ENV is production.
func (c *Core) IsProduction() bool { return c.Env == "production" }

var (
	coreOnce sync.Once
	core     *Core
	coreErr  error
)

// LoadCore returns the validated core configuration. The result is cached for the process.
func LoadCore() (*Core, error) {
	coreOnce.Do(func() { core, coreErr = parseCore(os.Getenv) })
	return core, coreErr
}

// MustCore is LoadCore for call sites that cannot continue without configuration.
func MustCore() *Core {
	c, err := LoadCore()
	if err != nil {
		panic(err)
	}
	return c
}

// Getenv abstracts os.Getenv for tests.
type Getenv func(string) string

func parseCore(get Getenv) (*Core, error) {
	var errs []error
	req := func(k string) string {
		v := strings.TrimSpace(get(k))
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", k))
		}
		return v
	}

	c := &Core{
		Env:              req("APP_ENV"),
		MongoURI:         req("MONGODB_URI"),
		MongoDB:          req("MONGODB_DB"),
		CronSecret:       req("CRON_SECRET"),
		RevalidateSecret: req("REVALIDATE_SECRET"),
		AppVersion:       strings.TrimSpace(get("APP_VERSION")),
		AlertWebhookURL:  strings.TrimSpace(get("ALERT_WEBHOOK_URL")),
	}
	if c.AppVersion == "" {
		c.AppVersion = "0.0.0-dev"
	}
	if c.Env != "" && c.Env != "development" && c.Env != "production" {
		errs = append(errs, fmt.Errorf("APP_ENV must be development or production, got %q", c.Env))
	}

	if raw := req("APP_URL"); raw != "" {
		u, err := url.Parse(raw)
		switch {
		case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
			errs = append(errs, fmt.Errorf("APP_URL must be an absolute http(s) URL"))
		case c.Env == "production" && u.Scheme != "https":
			errs = append(errs, fmt.Errorf("APP_URL must be https in production"))
		default:
			c.AppURL = u
			c.AppOrigin = u.Scheme + "://" + u.Host
		}
	}
	if raw := strings.TrimSpace(get("REVALIDATE_URL")); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			errs = append(errs, fmt.Errorf("REVALIDATE_URL must be an absolute http(s) URL"))
		} else {
			c.RevalidateURL = strings.TrimRight(raw, "/")
		}
	} else if c.AppURL != nil {
		c.RevalidateURL = c.AppOrigin + "/api/ops/revalidate"
	}

	for _, k := range []string{"CRON_SECRET", "REVALIDATE_SECRET"} {
		if v := get(k); v != "" && len(v) < 32 {
			errs = append(errs, fmt.Errorf("%s must be at least 32 characters", k))
		}
	}

	c.MongoMaxPool = 50
	if v := strings.TrimSpace(get("MONGODB_MAX_POOL")); v != "" {
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil || n == 0 {
			errs = append(errs, fmt.Errorf("MONGODB_MAX_POOL must be a positive integer"))
		} else {
			c.MongoMaxPool = n
		}
	}

	prefixes, err := ParseCIDRs(get("TRUSTED_PROXY_CIDRS"))
	if err != nil {
		errs = append(errs, err)
	}
	c.TrustedProxies = prefixes

	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return c, nil
}

// ParseCIDRs parses a comma-separated list of CIDR prefixes (or bare IPs).
func ParseCIDRs(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			a, err := netip.ParseAddr(part)
			if err != nil {
				return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS: invalid address %q", part)
			}
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS: invalid prefix %q", part)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
