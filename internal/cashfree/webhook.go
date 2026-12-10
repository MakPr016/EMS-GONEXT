package cashfree

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// Webhook verification errors.
var (
	ErrStale     = errors.New("webhook timestamp outside the accepted window")
	ErrSignature = errors.New("webhook signature invalid")
)

// MaxSkew is the accepted difference between the webhook timestamp and now.
const MaxSkew = 5 * time.Minute

// Sign computes Base64(HMAC-SHA256(timestamp + body, secret)).
func Sign(secret, timestamp string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(timestamp))
	m.Write(body)
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// parseTimestamp accepts Unix seconds or milliseconds.
func parseTimestamp(s string) (time.Time, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, false
	}
	if n > 1e12 {
		return time.UnixMilli(n), true
	}
	return time.Unix(n, 0), true
}

// Verify checks a webhook's timestamp window and signature against each secret (current and,
// during rotation, previous). The raw body must be the exact bytes received.
func Verify(secrets []string, timestamp, signature string, body []byte, now time.Time) error {
	ts, ok := parseTimestamp(timestamp)
	if !ok || math.Abs(float64(now.Sub(ts))) > float64(MaxSkew) {
		return ErrStale
	}
	got, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(got) == 0 {
		return ErrSignature
	}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		want, _ := base64.StdEncoding.DecodeString(Sign(s, timestamp, body))
		if hmac.Equal(got, want) {
			return nil
		}
	}
	return ErrSignature
}

// Webhook is a payment webhook payload.
type Webhook struct {
	Type      string `json:"type"`
	EventTime string `json:"event_time"`
	Data      struct {
		Order struct {
			OrderID       string            `json:"order_id"`
			OrderAmount   float64           `json:"order_amount"`
			OrderCurrency string            `json:"order_currency"`
			OrderTags     map[string]string `json:"order_tags"`
		} `json:"order"`
		Payment Payment `json:"payment"`
	} `json:"data"`
}

// Webhook kinds this app acts on. Both the documented "_WEBHOOK" names and the shorter form
// that appears in one Cashfree example are accepted.
func IsSuccess(t string) bool { return t == "PAYMENT_SUCCESS_WEBHOOK" || t == "PAYMENT_SUCCESS" }

// IsAttemptFailure reports failed or abandoned attempts: logged only, the order stays pending.
func IsAttemptFailure(t string) bool {
	switch t {
	case "PAYMENT_FAILED_WEBHOOK", "PAYMENT_FAILED", "PAYMENT_USER_DROPPED_WEBHOOK", "PAYMENT_USER_DROPPED":
		return true
	}
	return false
}

// ParseWebhook decodes a verified body.
func ParseWebhook(body []byte) (*Webhook, error) {
	var w Webhook
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, err
	}
	if w.Data.Payment.OrderID == "" {
		w.Data.Payment.OrderID = w.Data.Order.OrderID
	}
	return &w, nil
}

// redactKeys are removed from stored payloads (customer contact details and payment
// instrument identifiers).
var redactKeys = map[string]bool{
	"customer_email": true, "customer_phone": true, "customer_name": true, "customer_bank_account_number": true,
	"upi_id": true, "card_number": true, "card_holder_name": true, "bank_account_number": true, "channel": false,
}

// Redact returns a copy of a JSON payload with personal fields removed, for payment_events.
func Redact(raw []byte) map[string]any {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return map[string]any{"unparseable": true, "bytes": len(raw)}
	}
	if m, ok := redact(v).(map[string]any); ok {
		return m
	}
	return map[string]any{"value": redact(v)}
}

func redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if redactKeys[k] {
				out[k] = "[redacted]"
				continue
			}
			out[k] = redact(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = redact(e)
		}
		return out
	}
	return v
}
