// Package cashfree is a small client for the Cashfree Payment Gateway API (PG, x-api-version
// pinned in config, default 2025-01-01), plus webhook signature verification and a mock
// gateway for development and tests.
//
// Facts this package relies on (Cashfree docs, checked in Phase 3):
//   - POST /orders creates an order; order_id is 3–45 characters of [A-Za-z0-9_-]; at most
//     10 order_tags with values of at most 255 printable-ASCII characters and no double
//     quotes (tags.go); order_expiry_time is ISO 8601 and must be more than 15 min ahead
//     (both verified in sandbox).
//   - GET /orders/{id}; GET /orders/{id}/payments returns a list with payment_status
//     SUCCESS | NOT_ATTEMPTED | FAILED | USER_DROPPED | VOID | CANCELLED | PENDING.
//   - PATCH /orders/{id} {"order_status":"TERMINATED"} may answer TERMINATION_REQUESTED, and
//     cannot stop a payment that already succeeded.
//   - POST /recon lists payment events (with order_tags and customer details) for a date range,
//     paginated by cursor (limit ≤ 1000).
//   - Webhooks are signed: Base64(HMAC-SHA256(x-webhook-timestamp + raw body, client secret)).
//     Cashfree sends no webhook when an order expires.
package cashfree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Order statuses.
const (
	OrderActive               = "ACTIVE"
	OrderPaid                 = "PAID"
	OrderExpired              = "EXPIRED"
	OrderTerminated           = "TERMINATED"
	OrderTerminationRequested = "TERMINATION_REQUESTED"
)

// Payment statuses.
const (
	PaymentSuccess      = "SUCCESS"
	PaymentFailed       = "FAILED"
	PaymentUserDropped  = "USER_DROPPED"
	PaymentPending      = "PENDING"
	PaymentNotAttempted = "NOT_ATTEMPTED"
)

// ErrNotFound is returned when Cashfree has no such order.
var ErrNotFound = errors.New("cashfree: order not found")

// APIError is a non-2xx response.
type APIError struct {
	Status  int
	Code    string
	Type    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("cashfree: HTTP %d %s: %s", e.Status, e.Code, e.Message)
}

// Definitive reports whether retrying the same request cannot succeed (a 4xx other than rate
// limiting). Timeouts, 5xx and 429 are ambiguous: the request may or may not have taken effect.
func Definitive(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 && ae.Status != 429
}

// FlexString accepts a JSON string or number (cf_order_id / cf_payment_id appear as both).
type FlexString string

// UnmarshalJSON implements json.Unmarshaler.
func (f *FlexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = FlexString(v)
		return nil
	}
	*f = FlexString(s)
	return nil
}

// Customer is customer_details.
type Customer struct {
	CustomerID    string `json:"customer_id"`
	CustomerEmail string `json:"customer_email,omitempty"`
	CustomerPhone string `json:"customer_phone,omitempty"`
	CustomerName  string `json:"customer_name,omitempty"`
}

// CreateOrderRequest is the body of POST /orders.
type CreateOrderRequest struct {
	OrderID         string            `json:"order_id"`
	AmountPaise     int64             `json:"-"`
	OrderAmount     json.Number       `json:"order_amount"`
	OrderCurrency   string            `json:"order_currency"`
	Customer        Customer          `json:"customer_details"`
	Meta            *OrderMeta        `json:"order_meta,omitempty"`
	OrderExpiryTime string            `json:"order_expiry_time,omitempty"`
	OrderNote       string            `json:"order_note,omitempty"`
	OrderTags       map[string]string `json:"order_tags,omitempty"`
}

// OrderMeta carries the return and notify URLs.
type OrderMeta struct {
	ReturnURL string `json:"return_url,omitempty"`
	NotifyURL string `json:"notify_url,omitempty"`
}

// Order is Cashfree's order entity (the fields this app uses).
type Order struct {
	CFOrderID        FlexString        `json:"cf_order_id"`
	OrderID          string            `json:"order_id"`
	OrderAmount      float64           `json:"order_amount"`
	OrderCurrency    string            `json:"order_currency"`
	OrderStatus      string            `json:"order_status"`
	PaymentSessionID string            `json:"payment_session_id"`
	OrderExpiryTime  string            `json:"order_expiry_time"`
	OrderTags        map[string]string `json:"order_tags"`
	Customer         *Customer         `json:"customer_details,omitempty"`
}

// Payment is Cashfree's payment entity (the fields this app uses).
type Payment struct {
	CFPaymentID     FlexString `json:"cf_payment_id"`
	OrderID         string     `json:"order_id"`
	PaymentStatus   string     `json:"payment_status"`
	PaymentAmount   float64    `json:"payment_amount"`
	PaymentCurrency string     `json:"payment_currency"`
	PaymentMessage  string     `json:"payment_message"`
	PaymentTime     string     `json:"payment_time"`
	PaymentGroup    string     `json:"payment_group"`
}

// ReconRow is one row of POST /recon (payment events only are used).
type ReconRow struct {
	Event struct {
		Type   string  `json:"event_type"`
		Status string  `json:"event_status"`
		Amount float64 `json:"event_amount"`
		Time   string  `json:"event_time"`
	} `json:"event_details"`
	Order struct {
		OrderID       string            `json:"order_id"`
		OrderAmount   float64           `json:"order_amount"`
		OrderCurrency string            `json:"order_currency"`
		OrderTags     map[string]string `json:"order_tags"`
	} `json:"order_details"`
	Customer Customer `json:"customer_details"`
	Payment  struct {
		CFPaymentID     FlexString `json:"cf_payment_id"`
		Status          string     `json:"status"`
		PaymentAmount   float64    `json:"payment_amount"`
		PaymentCurrency string     `json:"payment_currency"`
		PaymentTime     string     `json:"payment_time"`
		PaymentGroup    string     `json:"payment_group"`
	} `json:"payment_details"`
}

// ReconPage is a page of POST /recon.
type ReconPage struct {
	Cursor string     `json:"cursor"`
	Limit  int        `json:"limit"`
	Data   []ReconRow `json:"data"`
}

// Client is the gateway API used by the order service.
type Client interface {
	CreateOrder(ctx context.Context, req CreateOrderRequest) (*Order, error)
	GetOrder(ctx context.Context, orderID string) (*Order, error)
	GetPayments(ctx context.Context, orderID string) ([]Payment, error)
	TerminateOrder(ctx context.Context, orderID string) (*Order, error)
	Recon(ctx context.Context, start, end time.Time, cursor string, limit int) (*ReconPage, error)
	Mode() string
}

// Amount formats paise as a rupee amount with two decimals ("499.00").
func Amount(paise int64) json.Number {
	return json.Number(fmt.Sprintf("%d.%02d", paise/100, paise%100))
}

// Paise converts a rupee amount from Cashfree to paise (rounded to the nearest paisa).
func Paise(rupees float64) int64 { return int64(math.Round(rupees * 100)) }

// ParseTime reads Cashfree's ISO 8601 timestamps.
func ParseTime(s string) (time.Time, bool) {
	for _, l := range []string{time.RFC3339, "2006-01-02T15:04:05-07:00", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// Truncate cuts s to at most n bytes on a rune boundary (tag values are limited to 255).
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// Atoi parses an integer tag ("" or invalid → 0).
func Atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
