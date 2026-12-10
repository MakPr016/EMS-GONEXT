package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Payments is the configuration for orders and Cashfree (Phase 3).
type Payments struct {
	// CashfreeMode is "sandbox", "production" or "mock". Mock runs the whole flow locally
	// (orders, a simulated checkout, signed webhooks) without Cashfree; it is refused in
	// production.
	CashfreeMode         string
	CashfreeClientID     string
	CashfreeClientSecret string
	// CashfreePrevSecret keeps webhooks signed with the previous secret valid during rotation.
	CashfreePrevSecret string
	CashfreeAPIVersion string

	// Hold is the Cashfree order lifetime; seats stay held for Hold + HoldGrace.
	Hold      time.Duration
	HoldGrace time.Duration
	// MaxActiveHolds caps a user's simultaneous unpaid orders per event.
	MaxActiveHolds int

	// Invoice snapshot data (format pending CA review, docs/ca-review.md).
	OrgName              string
	OrgAddress           string
	OrgGSTIN             string
	GSTPercent           int
	InvoiceComplimentary bool
}

// BaseURL is the Cashfree PG API base for the mode.
func (p *Payments) BaseURL() string {
	if p.CashfreeMode == "production" {
		return "https://api.cashfree.com/pg"
	}
	return "https://sandbox.cashfree.com/pg"
}

var (
	payOnce sync.Once
	pay     *Payments
	payErr  error
)

// LoadPayments returns the validated payments configuration (validated on first use).
func LoadPayments() (*Payments, error) {
	payOnce.Do(func() { pay, payErr = parsePayments(os.Getenv) })
	return pay, payErr
}

func parsePayments(get Getenv) (*Payments, error) {
	var errs []error
	p := &Payments{
		CashfreeMode:         strings.TrimSpace(get("CASHFREE_MODE")),
		CashfreeClientID:     strings.TrimSpace(get("CASHFREE_CLIENT_ID")),
		CashfreeClientSecret: strings.TrimSpace(get("CASHFREE_CLIENT_SECRET")),
		CashfreePrevSecret:   strings.TrimSpace(get("CASHFREE_PREVIOUS_CLIENT_SECRET")),
		CashfreeAPIVersion:   strings.TrimSpace(get("CASHFREE_API_VERSION")),
		OrgName:              strings.TrimSpace(get("ORG_NAME")),
		OrgAddress:           strings.TrimSpace(get("ORG_ADDRESS")),
		OrgGSTIN:             strings.TrimSpace(get("ORG_GSTIN")),
	}
	prod := strings.TrimSpace(get("APP_ENV")) == "production"
	switch p.CashfreeMode {
	case "sandbox", "production":
		if p.CashfreeClientID == "" || p.CashfreeClientSecret == "" {
			errs = append(errs, errors.New("CASHFREE_CLIENT_ID and CASHFREE_CLIENT_SECRET are required"))
		}
		if prod && p.CashfreeMode != "production" {
			errs = append(errs, errors.New("CASHFREE_MODE must be production when APP_ENV=production"))
		}
	case "mock":
		if prod {
			errs = append(errs, errors.New("CASHFREE_MODE=mock is not allowed in production"))
		}
		if p.CashfreeClientID == "" {
			p.CashfreeClientID = "mock-client"
		}
		if len(p.CashfreeClientSecret) < 16 {
			errs = append(errs, errors.New("CASHFREE_CLIENT_SECRET (any 16+ characters) is required in mock mode: it signs the simulated webhooks"))
		}
	case "":
		errs = append(errs, errors.New("CASHFREE_MODE is required (sandbox|production|mock)"))
	default:
		errs = append(errs, fmt.Errorf("CASHFREE_MODE %q is not supported (sandbox|production|mock)", p.CashfreeMode))
	}
	if p.CashfreeAPIVersion == "" {
		p.CashfreeAPIVersion = "2025-01-01"
	}
	minutes := func(key string, def, min, max int) time.Duration {
		v := strings.TrimSpace(get(key))
		if v == "" {
			return time.Duration(def) * time.Minute
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < min || n > max {
			errs = append(errs, fmt.Errorf("%s must be a whole number of minutes between %d and %d", key, min, max))
			return time.Duration(def) * time.Minute
		}
		return time.Duration(n) * time.Minute
	}
	// Cashfree's sandbox rejects order_expiry_time unless it is "more than 15 min" ahead
	// (order_expiry_time_invalid, verified 2026-12-10), so 16 is the floor: it leaves a
	// minute for the time between computing the expiry and Cashfree receiving it.
	p.Hold = minutes("HOLD_MINUTES", 20, 16, 60)
	p.HoldGrace = minutes("HOLD_GRACE_MINUTES", 5, 1, 30)
	p.MaxActiveHolds = 1
	if v := strings.TrimSpace(get("MAX_ACTIVE_HOLDS_PER_EVENT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 10 {
			errs = append(errs, errors.New("MAX_ACTIVE_HOLDS_PER_EVENT must be between 1 and 10"))
		} else {
			p.MaxActiveHolds = n
		}
	}
	p.GSTPercent = 0 // until the CA review settles the invoice format (docs/ca-review.md #1)
	if v := strings.TrimSpace(get("GST_PERCENT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 28 {
			errs = append(errs, errors.New("GST_PERCENT must be between 0 and 28"))
		} else {
			p.GSTPercent = n
		}
	}
	p.InvoiceComplimentary = strings.TrimSpace(get("INVOICE_COMPLIMENTARY")) == "true"
	if p.OrgName == "" {
		if prod {
			errs = append(errs, errors.New("ORG_NAME is required in production (it appears on invoices)"))
		}
		p.OrgName = "gonext (development)"
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid payments configuration: %w", errors.Join(errs...))
	}
	return p, nil
}
