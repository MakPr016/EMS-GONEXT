package orders

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/cashfree"
	"gonext/internal/db"
	"gonext/internal/logx"
	"gonext/internal/ratelimit"
)

// WebhookResult tells the handler what to answer.
type WebhookResult struct {
	Status int
	Reason string
}

// BadWebhookLimit caps stale or badly signed webhooks per IP. It is checked before such a
// request is logged, so a flood cannot fill payment_events (plan R3 §4.2).
var BadWebhookLimit = ratelimit.Rule{Bucket: "webhook_bad", Limit: 30, Window: 10 * time.Minute}

// HandleWebhook verifies and applies a Cashfree payment webhook (plan §4). Processing is
// idempotent, so Cashfree's at-least-once retries are safe; a duplicate is processed again,
// which is a no-op once settled.
func (s *Service) HandleWebhook(ctx context.Context, raw []byte, h http.Header, ip string) WebhookResult {
	now := s.now()
	ts, sig := h.Get("x-webhook-timestamp"), h.Get("x-webhook-signature")
	if err := cashfree.Verify(s.Secrets, ts, sig, raw, now); err != nil {
		if !ratelimit.Hit(ctx, s.D, BadWebhookLimit, "ip:"+ip, now).Allowed {
			return WebhookResult{Status: http.StatusTooManyRequests, Reason: "rate_limited"}
		}
		reason := "invalid_signature"
		if errors.Is(err, cashfree.ErrStale) {
			reason = "stale_timestamp"
		}
		s.logWebhook(ctx, raw, "rejected", "", "", false, reason, ip)
		return WebhookResult{Status: http.StatusUnauthorized, Reason: reason}
	}
	w, err := cashfree.ParseWebhook(raw)
	if err != nil {
		s.logWebhook(ctx, raw, "unparseable", "", "", true, "invalid json", ip)
		return WebhookResult{Status: http.StatusBadRequest, Reason: "invalid_json"}
	}
	orderNo := w.Data.Order.OrderID
	payID := string(w.Data.Payment.CFPaymentID)
	s.logWebhook(ctx, raw, w.Type, orderNo, payID, true, "", ip)

	o, err := s.ByNo(ctx, orderNo)
	if errors.Is(err, ErrNotFound) {
		// Possible after a database restore: cmd/ops recover-orders rebuilds it from Cashfree.
		logx.L(ctx).Warn("webhook for unknown order", "orderNo", orderNo, "type", w.Type)
		return WebhookResult{Status: http.StatusOK, Reason: "unknown_order"}
	}
	if err != nil {
		return WebhookResult{Status: http.StatusInternalServerError, Reason: "db"}
	}
	switch {
	case cashfree.IsSuccess(w.Type):
		p := w.Data.Payment
		if p.PaymentCurrency == "" {
			p.PaymentCurrency = w.Data.Order.OrderCurrency
		}
		if err := s.applySuccess(ctx, o, &p, "webhook"); err != nil {
			logx.L(ctx).Error("webhook settle failed", "orderNo", orderNo, "err", err)
			return WebhookResult{Status: http.StatusInternalServerError, Reason: "settle_failed"} // Cashfree retries
		}
	case cashfree.IsAttemptFailure(w.Type):
		at, ok := cashfree.ParseTime(w.Data.Payment.PaymentTime)
		if !ok {
			at = now
		}
		s.setAttempt(ctx, o, Attempt{Status: w.Data.Payment.PaymentStatus, At: at, Message: truncate(w.Data.Payment.PaymentMessage, 200)})
	}
	return WebhookResult{Status: http.StatusOK}
}

func (s *Service) logWebhook(ctx context.Context, raw []byte, typ, orderNo, payID string, valid bool, reason, ip string) {
	doc := bson.M{"source": "webhook", "type": typ, "signatureValid": valid, "rawPayload": cashfree.Redact(raw),
		"receivedAt": s.now(), "schemaV": PaymentEventSchemaV, "ip": ip}
	if orderNo != "" {
		doc["orderNo"] = orderNo
	}
	if payID != "" {
		doc["cfPaymentId"] = payID
	}
	if reason != "" {
		doc["reason"] = reason
	}
	if _, err := s.D.Collection(db.CollPaymentEvents).InsertOne(context.WithoutCancel(ctx), doc); err != nil && !db.IsDuplicateKey(err) {
		logx.L(ctx).Error("payment_events insert failed", "err", err)
	}
}

// Simulate drives the mock gateway (CASHFREE_MODE=mock only): it records a payment attempt and
// delivers the signed webhook through the normal verification path.
func (s *Service) Simulate(ctx context.Context, uid bson.ObjectID, orderNo, outcome string) (*Order, error) {
	m, ok := s.CF.(*cashfree.Mock)
	if !ok {
		return nil, ErrNotFound
	}
	o, err := s.Owned(ctx, uid, orderNo)
	if err != nil {
		return nil, err
	}
	sim, err := m.Simulate(ctx, o.OrderNo, outcome, 0)
	if err != nil {
		return nil, invalid("outcome", err.Error())
	}
	h := http.Header{}
	h.Set("x-webhook-timestamp", sim.Timestamp)
	h.Set("x-webhook-signature", sim.Signature)
	if r := s.HandleWebhook(ctx, sim.Body, h, "mock"); r.Status != http.StatusOK {
		return nil, errors.New("mock webhook rejected: " + r.Reason)
	}
	return s.load(ctx, o.ID)
}
