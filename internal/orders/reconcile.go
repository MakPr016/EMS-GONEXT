package orders

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/alert"
	"gonext/internal/cashfree"
	"gonext/internal/logx"
)

// CheckThrottle limits how often one order is checked with Cashfree (page polls, verify).
const CheckThrottle = 10 * time.Second

// claimCheck takes the per-order check slot (race-free: a conditional update on
// cf.lastCheckedAt). Returns false if the order was checked within CheckThrottle.
func (s *Service) claimCheck(ctx context.Context, o *Order) (bool, error) {
	now := s.now()
	res, err := s.orders().UpdateOne(ctx, bson.M{"_id": o.ID, "$or": bson.A{
		bson.M{"cf.lastCheckedAt": nil}, bson.M{"cf.lastCheckedAt": bson.M{"$lt": now.Add(-CheckThrottle)}},
	}}, bson.M{"$set": bson.M{"cf.lastCheckedAt": now}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

// Reconcile asks Cashfree for the order's real state and applies it (throttled per order).
// It is the single place that decides from Cashfree data, used by page polls, verify, owner
// cancel, cron and order recovery.
func (s *Service) Reconcile(ctx context.Context, o *Order) (*Order, error) {
	ok, err := s.claimCheck(ctx, o)
	if err != nil || !ok {
		return s.load(ctx, o.ID)
	}
	if err := s.reconcile(ctx, o); err != nil {
		return nil, err
	}
	return s.load(ctx, o.ID)
}

func (s *Service) reconcile(ctx context.Context, o *Order) error {
	now := s.now()
	if o.AmountPaise == 0 {
		if o.Status == StatusCreated {
			return s.settleSuccess(ctx, o, "free", "free")
		}
		return nil
	}
	// A created order may or may not exist at Cashfree (ambiguous create).
	if o.Status == StatusCreated && o.CF.CFOrderID == "" {
		cfo, err := s.CF.GetOrder(ctx, o.OrderNo)
		switch {
		case errors.Is(err, cashfree.ErrNotFound):
			if now.Sub(o.CreatedAt) > time.Minute {
				_, err := s.release(ctx, o, StatusFailed, "cashfree_order_missing")
				return err
			}
			return nil
		case err != nil:
			return err
		}
		exp := now.Add(s.Cfg.Hold)
		if err := s.markPending(ctx, o, cfo, exp); err != nil {
			return err
		}
		if o, err = s.load(ctx, o.ID); err != nil {
			return err
		}
	}
	payments, err := s.CF.GetPayments(ctx, o.OrderNo)
	if errors.Is(err, cashfree.ErrNotFound) {
		payments, err = nil, nil
	}
	if err != nil {
		return err
	}
	if len(payments) > 0 {
		s.logEvent(ctx, "reconcile", "get_payments", o.OrderNo, payments, nil, "")
	}
	for _, p := range payments {
		if p.PaymentStatus == cashfree.PaymentSuccess {
			return s.applySuccess(ctx, o, &p, "reconcile")
		}
	}
	s.recordAttempt(ctx, o, payments)

	if o.Status != StatusCreated && o.Status != StatusPending {
		return nil // closed order without a successful payment: nothing to do
	}
	cfo, err := s.CF.GetOrder(ctx, o.OrderNo)
	if errors.Is(err, cashfree.ErrNotFound) {
		_, err = s.release(ctx, o, StatusFailed, "cashfree_order_missing")
		return err
	}
	if err != nil {
		return err
	}
	switch cfo.OrderStatus {
	case cashfree.OrderExpired:
		_, err = s.release(ctx, o, StatusExpired, "cashfree_order_expired")
	case cashfree.OrderTerminated:
		_, err = s.release(ctx, o, StatusFailed, "cashfree_order_terminated")
	case cashfree.OrderPaid:
		// PAID without a SUCCESS payment in the list: payments may lag; check again later.
		logx.L(ctx).Warn("cashfree order PAID without a successful payment yet", "orderNo", o.OrderNo)
	default:
		if o.HoldExpiresAt != nil && now.After(*o.HoldExpiresAt) {
			// Our hold ended (Cashfree's expiry plus grace) but Cashfree still shows the order
			// active: stop further payments, then expire. A payment that slips through later is
			// settled by the late path.
			if _, terr := s.CF.TerminateOrder(ctx, o.OrderNo); terr != nil && !errors.Is(terr, cashfree.ErrNotFound) {
				logx.L(ctx).Warn("terminate on expiry failed", "orderNo", o.OrderNo, "err", terr)
			}
			_, err = s.release(ctx, o, StatusExpired, "hold_expired")
		}
	}
	return err
}

// applySuccess checks a successful payment against the order (plan §4.5 assertions) and settles
// it. A mismatch is logged and alerted, never applied.
func (s *Service) applySuccess(ctx context.Context, o *Order, p *cashfree.Payment, via string) error {
	reason := ""
	switch {
	case p.OrderID != "" && p.OrderID != o.OrderNo:
		reason = "order_id mismatch"
	case cashfree.Paise(p.PaymentAmount) != o.AmountPaise:
		reason = "amount mismatch"
	case p.PaymentCurrency != "" && p.PaymentCurrency != "INR":
		reason = "currency mismatch"
	case p.PaymentStatus != cashfree.PaymentSuccess:
		reason = "status is not SUCCESS"
	}
	if reason != "" {
		s.logEvent(ctx, via, "mismatch", o.OrderNo, p, errors.New(reason), string(p.CFPaymentID))
		alert.Raise(ctx, "payment_mismatch", "payment does not match its order", "orderNo", o.OrderNo, "reason", reason)
		return nil
	}
	return s.settleSuccess(ctx, o, string(p.CFPaymentID), p.PaymentGroup)
}

// recordAttempt stores the most recent failed or abandoned attempt (the order stays pending and
// keeps its seats; the buyer can try again with the same checkout session).
func (s *Service) recordAttempt(ctx context.Context, o *Order, payments []cashfree.Payment) {
	var last *cashfree.Payment
	var lastAt time.Time
	for i := range payments {
		p := &payments[i]
		if p.PaymentStatus != cashfree.PaymentFailed && p.PaymentStatus != cashfree.PaymentUserDropped {
			continue
		}
		t, _ := cashfree.ParseTime(p.PaymentTime)
		if last == nil || t.After(lastAt) {
			last, lastAt = p, t
		}
	}
	if last == nil {
		return
	}
	if lastAt.IsZero() {
		lastAt = s.now()
	}
	s.setAttempt(ctx, o, Attempt{Status: last.PaymentStatus, At: lastAt, Message: truncate(last.PaymentMessage, 200)})
}

func (s *Service) setAttempt(ctx context.Context, o *Order, a Attempt) {
	_, _ = s.orders().UpdateOne(ctx, bson.M{"_id": o.ID, "status": bson.M{"$in": activeStatuses},
		"$or": bson.A{bson.M{"cf.lastAttempt": nil}, bson.M{"cf.lastAttempt.at": bson.M{"$lte": a.At}}}},
		bson.M{"$set": bson.M{"cf.lastAttempt": a, "updatedAt": s.now()}})
}

// Cancel is the owner's cancel (plan R3 A1.1): Cashfree is re-checked first, and a payment that
// already succeeded wins. Otherwise the Cashfree order is terminated (best effort) and the seats
// are released; a payment that still completes later takes the late path.
func (s *Service) Cancel(ctx context.Context, uid bson.ObjectID, orderNo string) (*Order, error) {
	o, err := s.Owned(ctx, uid, orderNo)
	if err != nil {
		return nil, err
	}
	if o.Status != StatusCreated && o.Status != StatusPending {
		return nil, ErrNotCancellable
	}
	if o.AmountPaise > 0 {
		payments, err := s.CF.GetPayments(ctx, o.OrderNo)
		if err != nil && !errors.Is(err, cashfree.ErrNotFound) {
			return nil, ErrPaymentProvider
		}
		for _, p := range payments {
			if p.PaymentStatus == cashfree.PaymentSuccess {
				if err := s.applySuccess(ctx, o, &p, "api"); err != nil {
					return nil, err
				}
				return s.load(ctx, o.ID)
			}
		}
		if _, err := s.CF.TerminateOrder(ctx, o.OrderNo); err != nil && !errors.Is(err, cashfree.ErrNotFound) {
			logx.L(ctx).Warn("terminate on cancel failed", "orderNo", o.OrderNo, "err", err)
		}
	}
	if _, err := s.release(ctx, o, StatusCancelled, ReasonCancelledByBuyer); err != nil {
		return nil, err
	}
	return s.load(ctx, o.ID)
}

// ---------------------------------------------------------------------------------------------
// Cron
// ---------------------------------------------------------------------------------------------

// RunReconcile checks pending orders that haven't been checked for 2 minutes (a backstop for
// missed webhooks), created orders older than a minute (ambiguous creates), and recently closed
// orders that were ever pending (late successes), until ctx is done.
func (s *Service) RunReconcile(ctx context.Context) (processed, remaining int64, err error) {
	now := s.now()
	stale := now.Add(-2 * time.Minute)
	f := bson.M{"$or": bson.A{
		bson.M{"status": StatusPending, "$or": bson.A{bson.M{"cf.lastCheckedAt": nil}, bson.M{"cf.lastCheckedAt": bson.M{"$lt": stale}}}},
		bson.M{"status": StatusCreated, "createdAt": bson.M{"$lt": now.Add(-time.Minute)},
			"$or": bson.A{bson.M{"cf.lastCheckedAt": nil}, bson.M{"cf.lastCheckedAt": bson.M{"$lt": stale}}}},
		bson.M{"status": bson.M{"$in": lateStatuses}, "everPending": true, "updatedAt": bson.M{"$gt": now.Add(-24 * time.Hour)},
			"$or": bson.A{bson.M{"cf.lastCheckedAt": nil}, bson.M{"cf.lastCheckedAt": bson.M{"$lt": now.Add(-10 * time.Minute)}}}},
	}}
	return s.sweep(ctx, f)
}

// RunExpire settles orders whose hold has passed (always re-checking Cashfree first).
func (s *Service) RunExpire(ctx context.Context) (processed, remaining int64, err error) {
	return s.sweep(ctx, bson.M{"status": bson.M{"$in": activeStatuses}, "holdExpiresAt": bson.M{"$lt": s.now()}})
}

func (s *Service) sweep(ctx context.Context, f bson.M) (processed, remaining int64, err error) {
	seen := map[bson.ObjectID]bool{}
	for ctx.Err() == nil {
		cur, err := s.orders().Find(ctx, f, options.Find().SetSort(bson.D{{Key: "updatedAt", Value: 1}}).SetLimit(50))
		if err != nil {
			return processed, 0, err
		}
		var batch []Order
		if err := cur.All(ctx, &batch); err != nil {
			return processed, 0, err
		}
		progressed := false
		for i := range batch {
			o := &batch[i]
			if seen[o.ID] || ctx.Err() != nil {
				continue
			}
			seen[o.ID] = true
			progressed = true
			ok, err := s.claimCheck(ctx, o)
			if err != nil {
				return processed, 0, err
			}
			if !ok {
				continue
			}
			if err := s.reconcile(ctx, o); err != nil {
				logx.L(ctx).Warn("reconcile failed", "orderNo", o.OrderNo, "err", err)
				continue
			}
			processed++
		}
		if !progressed {
			break
		}
	}
	remaining, _ = s.orders().CountDocuments(context.WithoutCancel(ctx), f)
	return processed, remaining, nil
}

// ---------------------------------------------------------------------------------------------
// Event cancellation, phase 1 (plan R4 §1.3b)
// ---------------------------------------------------------------------------------------------

// CancelEventOrders terminates the Cashfree orders of an event's created/pending orders and
// cancels them, releasing their seats. A payment that already succeeded is settled instead
// (it becomes paid_needs_refund, since the event is closed). Any error stops the run; the job
// retries it later.
func (s *Service) CancelEventOrders(ctx context.Context, eventID bson.ObjectID, reason string) error {
	seen := map[bson.ObjectID]bool{}
	for ctx.Err() == nil {
		cur, err := s.orders().Find(ctx, bson.M{"eventId": eventID, "status": bson.M{"$in": activeStatuses}},
			options.Find().SetLimit(100))
		if err != nil {
			return err
		}
		var batch []Order
		if err := cur.All(ctx, &batch); err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		fresh := 0
		for i := range batch {
			o := &batch[i]
			if seen[o.ID] {
				continue
			}
			seen[o.ID] = true
			fresh++
			if o.AmountPaise > 0 {
				payments, err := s.CF.GetPayments(ctx, o.OrderNo)
				if err != nil && !errors.Is(err, cashfree.ErrNotFound) {
					return err
				}
				settled := false
				for _, p := range payments {
					if p.PaymentStatus == cashfree.PaymentSuccess {
						if err := s.applySuccess(ctx, o, &p, "api"); err != nil {
							return err
						}
						settled = true
						break
					}
				}
				if settled {
					continue
				}
				if _, err := s.CF.TerminateOrder(ctx, o.OrderNo); err != nil && !errors.Is(err, cashfree.ErrNotFound) {
					return err
				}
			}
			if _, err := s.release(ctx, o, StatusCancelled, reason); err != nil {
				return err
			}
		}
		if fresh == 0 {
			// Orders that could not be settled (e.g. a payment mismatch, already alerted).
			return errors.New("some orders of the event are still open; see the payment_mismatch alert")
		}
	}
	return ctx.Err()
}
