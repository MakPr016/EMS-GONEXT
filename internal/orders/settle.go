package orders

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/alert"
	"gonext/internal/cashfree"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/logx"
	"gonext/internal/outbox"
	"gonext/internal/secure"
)

// PaymentEventSchemaV is the current payment_events shape.
const PaymentEventSchemaV = 1

// logEvent appends a payment_events row. payload is marshalled to JSON and redacted. It never
// fails the caller: losing a log row must not lose the business change it describes, and the
// change itself is recorded in the order's statusHistory.
func (s *Service) logEvent(ctx context.Context, source, typ, orderNo string, payload any, callErr error, cfPaymentID string) {
	doc := bson.M{"source": source, "type": typ, "signatureValid": source != "webhook", "receivedAt": s.now(), "schemaV": PaymentEventSchemaV}
	if orderNo != "" {
		doc["orderNo"] = orderNo
	}
	if cfPaymentID != "" {
		doc["cfPaymentId"] = cfPaymentID
	}
	if payload != nil {
		if raw, err := json.Marshal(payload); err == nil && string(raw) != "null" {
			doc["rawPayload"] = cashfree.Redact(raw)
		}
	}
	if callErr != nil {
		doc["reason"] = truncate(callErr.Error(), 500)
	}
	if _, err := s.D.Collection(db.CollPaymentEvents).InsertOne(context.WithoutCancel(ctx), doc); err != nil && !db.IsDuplicateKey(err) {
		logx.L(ctx).Error("payment_events insert failed", "err", err, "type", typ, "orderNo", orderNo)
	}
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// release moves an order out of created/pending (failed, expired or cancelled) and frees its
// seats in the same transaction. Returns false if the order had already moved on.
func (s *Service) release(ctx context.Context, o *Order, status, reason string) (bool, error) {
	moved := false
	err := db.WithTx(ctx, s.Client, func(tx context.Context) error {
		moved = false
		now := s.now()
		set := bson.M{"status": status, "updatedAt": now}
		if status == StatusCancelled {
			set["cancelReason"] = reason
		}
		res, err := s.orders().UpdateOne(tx, bson.M{"_id": o.ID, "status": bson.M{"$in": activeStatuses}}, bson.M{
			"$set": set, "$push": bson.M{"statusHistory": HistoryEntry{Status: status, At: now, Reason: reason}},
		})
		if err != nil || res.MatchedCount == 0 {
			return err
		}
		if _, err := s.events().UpdateOne(tx, bson.M{"_id": o.EventID}, bson.M{"$inc": bson.M{"reservedCount": -o.Quantity}}); err != nil {
			return err
		}
		moved = true
		return nil
	})
	return moved, err
}

// errEventGone aborts MarkPaid when the event was cancelled or deleted while the order was
// pending.
var errEventGone = errors.New("event no longer open")

// settleSuccess applies a confirmed successful payment to an order, whatever state it is in.
// It is idempotent: an order that is already paid is left alone.
func (s *Service) settleSuccess(ctx context.Context, o *Order, paymentID, method string) error {
	var alertReason string
	err := db.WithTx(ctx, s.Client, func(tx context.Context) error {
		alertReason = ""
		cur, err := s.load(tx, o.ID)
		if err != nil {
			return err
		}
		switch cur.Status {
		case StatusPaid, StatusPaidNeedsRefund:
			return nil
		case StatusCreated, StatusPending:
			err := s.markPaid(tx, cur, paymentID, method)
			if !errors.Is(err, errEventGone) {
				return err
			}
			// The event closed while the buyer was paying: abort and redo as a refund case.
			return errEventGone
		default: // expired, cancelled, failed
			r, err := s.markPaidLate(tx, cur, paymentID, method)
			alertReason = r
			return err
		}
	})
	if errors.Is(err, errEventGone) {
		err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
			cur, err := s.load(tx, o.ID)
			if err != nil {
				return err
			}
			if cur.Status != StatusCreated && cur.Status != StatusPending {
				return nil
			}
			reason, err := s.closedReason(tx, cur.EventID)
			if err != nil {
				return err
			}
			alertReason = reason
			return s.markNeedsRefund(tx, cur, paymentID, method, reason, true)
		})
	}
	if err != nil {
		return err
	}
	if alertReason != "" {
		alert.Raise(ctx, "payment_needs_refund", "payment received for an order that cannot be fulfilled",
			"orderNo", o.OrderNo, "reason", alertReason)
	}
	s.sendConfirmation(ctx, o.OrderNo)
	return nil
}

// closedReason explains why an event can't take a late payment.
func (s *Service) closedReason(tx context.Context, eventID bson.ObjectID) (string, error) {
	var ev events.Event
	err := s.events().FindOne(tx, bson.M{"_id": eventID}).Decode(&ev)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		return RefundEventMissing, nil
	case err != nil:
		return "", err
	case ev.Deleted():
		return RefundEventDeleted, nil
	case ev.Status == events.StatusCancelled:
		return RefundEventCancelled, nil
	}
	return RefundNoCapacity, nil
}

// markPaid settles a created/pending order (plan §6): status, tickets, invoice, email, and last
// the event counters, which also require the event to still be open.
func (s *Service) markPaid(tx context.Context, o *Order, paymentID, method string) error {
	now := s.now()
	res, err := s.orders().UpdateOne(tx, bson.M{"_id": o.ID, "status": bson.M{"$in": activeStatuses}}, bson.M{
		"$set":  bson.M{"status": StatusPaid, "paidAt": now, "cf.paymentId": paymentID, "cf.method": method, "updatedAt": now},
		"$push": bson.M{"statusHistory": HistoryEntry{Status: StatusPaid, At: now}},
	})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return nil // settled concurrently
	}
	if _, err := s.issue(tx, o, now); err != nil {
		return err
	}
	r, err := s.events().UpdateOne(tx, bson.M{"_id": o.EventID, "status": events.StatusPublished, "deletedAt": nil},
		bson.M{"$inc": bson.M{"soldCount": o.Quantity, "reservedCount": -o.Quantity}})
	if err != nil {
		return err
	}
	if r.MatchedCount == 0 {
		return errEventGone
	}
	return nil
}

// markPaidLate settles an expired, cancelled or failed order whose payment succeeded anyway
// (plan R4 §1.3a). The capacity decision comes first: if the event is open and has room the
// order becomes paid; otherwise paid_needs_refund. Returns the refund reason, if any.
func (s *Service) markPaidLate(tx context.Context, o *Order, paymentID, method string) (string, error) {
	r, err := s.events().UpdateOne(tx, bson.M{
		"_id": o.EventID, "status": events.StatusPublished, "deletedAt": nil,
		"$expr": bson.M{"$lte": bson.A{bson.M{"$add": bson.A{"$soldCount", "$reservedCount", o.Quantity}}, "$capacity"}},
	}, bson.M{"$inc": bson.M{"soldCount": o.Quantity}})
	if err != nil {
		return "", err
	}
	if r.MatchedCount == 0 {
		reason, err := s.closedReason(tx, o.EventID)
		if err != nil {
			return "", err
		}
		return reason, s.markNeedsRefund(tx, o, paymentID, method, reason, false)
	}
	now := s.now()
	res, err := s.orders().UpdateOne(tx, bson.M{"_id": o.ID, "status": bson.M{"$in": lateStatuses}}, bson.M{
		"$set":  bson.M{"status": StatusPaid, "paidAt": now, "cf.paymentId": paymentID, "cf.method": method, "updatedAt": now},
		"$push": bson.M{"statusHistory": HistoryEntry{Status: StatusPaid, At: now, Reason: "late_payment"}},
	})
	if err != nil {
		return "", err
	}
	if res.MatchedCount == 0 {
		return "", errors.New("order changed during late settlement") // aborts and retries the transaction
	}
	_, err = s.issue(tx, o, now)
	return "", err
}

// markNeedsRefund records money received for an order that gets no tickets: a receipt (not a
// tax invoice), an email and, after commit, an alert. fromHold releases the order's held seats.
func (s *Service) markNeedsRefund(tx context.Context, o *Order, paymentID, method, reason string, fromHold bool) error {
	now := s.now()
	from := lateStatuses
	if fromHold {
		from = activeStatuses
	}
	res, err := s.orders().UpdateOne(tx, bson.M{"_id": o.ID, "status": bson.M{"$in": from}}, bson.M{
		"$set": bson.M{"status": StatusPaidNeedsRefund, "needsRefund": true, "refundReason": reason, "paidAt": now,
			"cf.paymentId": paymentID, "cf.method": method, "updatedAt": now},
		"$push": bson.M{"statusHistory": HistoryEntry{Status: StatusPaidNeedsRefund, At: now, Reason: reason}},
	})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return errors.New("order changed during refund settlement")
	}
	if fromHold {
		if _, err := s.events().UpdateOne(tx, bson.M{"_id": o.EventID}, bson.M{"$inc": bson.M{"reservedCount": -o.Quantity}}); err != nil {
			return err
		}
	}
	if _, err := s.D.Collection(db.CollReceipts).InsertOne(tx, bson.M{
		"status": "pending_number", "orderId": o.ID, "orderNo": o.OrderNo, "eventId": o.EventID, "userId": o.UserID,
		"amountPaise": o.AmountPaise, "paymentRef": paymentID, "reason": reason, "paidAt": now, "createdAt": now,
	}); err != nil {
		return err
	}
	title := s.eventTitle(tx, o.EventID)
	_, err = outbox.Enqueue(tx, s.D, outbox.Msg{
		Kind: "payment_received_needs_refund", To: o.Buyer.Email, DedupeKey: "needs_refund:" + o.OrderNo,
		Payload: bson.M{"Name": o.Buyer.Name, "Title": title, "Amount": rupees(o.AmountPaise), "OrderNo": o.OrderNo,
			"Reason": refundText[reason], "path": "/orders/" + o.OrderNo},
	})
	return err
}

var refundText = map[string]string{
	RefundEventCancelled: "the event was cancelled",
	RefundEventDeleted:   "the event was removed",
	RefundNoCapacity:     "the event sold out before your payment completed",
	RefundEventMissing:   "the event is no longer available",
}

func rupees(paise int64) string {
	return "₹" + strings.TrimSuffix(strings.TrimSuffix(string(cashfree.Amount(paise)), "00"), ".")
}

func (s *Service) eventTitle(ctx context.Context, id bson.ObjectID) string {
	var ev events.Event
	if err := s.events().FindOne(ctx, bson.M{"_id": id}).Decode(&ev); err != nil {
		return "your event"
	}
	return ev.Title
}

// issue creates the tickets, the (unnumbered) invoice and the confirmation email of a paid
// order, inside tx.
func (s *Service) issue(tx context.Context, o *Order, now time.Time) (*events.Event, error) {
	var ev events.Event
	if err := s.events().FindOne(tx, bson.M{"_id": o.EventID}).Decode(&ev); err != nil {
		return nil, err
	}
	docs := make([]any, 0, o.Quantity)
	for i := 0; i < o.Quantity; i++ {
		name := o.Buyer.Name
		if i < len(o.AttendeeNames) {
			name = o.AttendeeNames[i]
		}
		docs = append(docs, Ticket{
			ID: bson.NewObjectID(), TicketNo: "T" + secure.RandomCrockford(12), OrderID: o.ID, OrderNo: o.OrderNo, Seq: i + 1,
			EventID: o.EventID, UserID: o.UserID, AttendeeName: name, QRSecret: secure.RandomToken(16), Status: "valid", CreatedAt: now,
		})
	}
	if _, err := s.D.Collection(db.CollTickets).InsertMany(tx, docs); err != nil {
		return nil, err
	}
	if o.AmountPaise > 0 || (o.Source == SourceAdmin && s.Cfg.InvoiceComplimentary) {
		if _, err := s.D.Collection(db.CollInvoices).InsertOne(tx, s.invoiceDoc(o, &ev, now)); err != nil {
			return nil, err
		}
	}
	_, err := outbox.Enqueue(tx, s.D, outbox.Msg{
		Kind: "order_confirmation", To: o.Buyer.Email, DedupeKey: "order_confirmation:" + o.OrderNo,
		Payload: bson.M{"Name": o.Buyer.Name, "Title": ev.Title, "When": events.WhenText(&ev), "Where": whereText(&ev),
			"Quantity": o.Quantity, "Amount": amountText(o.AmountPaise), "OrderNo": o.OrderNo, "path": "/orders/" + o.OrderNo},
	})
	return &ev, err
}

func amountText(paise int64) string {
	if paise == 0 {
		return "Free"
	}
	return rupees(paise)
}

func whereText(e *events.Event) string {
	switch {
	case e.Venue != nil && e.Venue.Address != "":
		return e.Venue.Name + ", " + e.Venue.Address
	case e.Venue != nil:
		return e.Venue.Name
	case e.OnlineURL != nil:
		return "Online (the link is on your order page)"
	}
	return ""
}

// invoiceDoc is the full snapshot of an invoice, created unnumbered (status pending_number);
// numbering is done by the assign_invoice_numbers job (Phase 5). Prices are treated as
// GST-inclusive pending CA review (docs/ca-review.md).
func (s *Service) invoiceDoc(o *Order, ev *events.Event, now time.Time) bson.M {
	total := o.AmountPaise
	gst := int64(s.Cfg.GSTPercent)
	taxable := total
	if gst > 0 {
		taxable = (total*100 + (100+gst)/2) / (100 + gst)
	}
	venue := ""
	if ev.Venue != nil {
		venue = ev.Venue.Name
	}
	return bson.M{
		"status": "pending_number", "paidAt": now, "orderId": o.ID, "orderNo": o.OrderNo, "eventId": o.EventID, "userId": o.UserID,
		"snapshot": bson.M{
			"org":   bson.M{"name": s.Cfg.OrgName, "address": s.Cfg.OrgAddress, "gstin": s.Cfg.OrgGSTIN},
			"buyer": bson.M{"name": o.Buyer.Name, "email": o.Buyer.Email, "phone": o.Buyer.Phone},
			"event": bson.M{"title": ev.Title, "startsAt": ev.StartsAt, "timezone": ev.Timezone, "venue": venue},
		},
		"lines": bson.A{bson.M{"description": ev.Title + " — ticket", "quantity": o.Quantity,
			"unitPaise": o.UnitPricePaise, "amountPaise": total}},
		"totals": bson.M{"totalPaise": total, "taxablePaise": taxable, "gstPercent": gst, "gstPaise": total - taxable,
			"priceIncludesGst": true},
		"createdAt": now,
	}
}

// sendConfirmation makes one best-effort immediate send of the order's email (the cron drain
// delivers it otherwise).
func (s *Service) sendConfirmation(ctx context.Context, orderNo string) {
	if s.Sender == nil {
		return
	}
	var row struct {
		ID bson.ObjectID `bson:"_id"`
	}
	for _, key := range []string{"order_confirmation:" + orderNo, "needs_refund:" + orderNo} {
		if err := s.D.Collection(db.CollOutbox).FindOne(ctx, bson.M{"dedupeKey": key, "status": outbox.StatusPending}).Decode(&row); err == nil {
			_ = s.Sender.SendNow(ctx, row.ID)
		}
	}
}
