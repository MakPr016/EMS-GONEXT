package orders

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/audit"
	"gonext/internal/cashfree"
	"gonext/internal/db"
	"gonext/internal/phone"
)

// RecoverReport summarises a recover-orders run.
type RecoverReport struct {
	Scanned      int      `json:"scanned"`      // Cashfree payment rows read
	Recovered    int      `json:"recovered"`    // orders rebuilt from Cashfree data
	StubsCreated int      `json:"stubsCreated"` // accounts created as stubs for unknown buyers
	Transitioned int      `json:"transitioned"` // orders whose status changed
	NeedsRefund  int      `json:"needsRefund"`  // orders that ended paid_needs_refund
	Errors       []string `json:"errors"`
}

type recoveredOrder struct {
	id        string
	tags      map[string]string
	customer  cashfree.Customer
	amount    int64
	success   *cashfree.Payment
	firstSeen time.Time
}

// Recover rebuilds orders that exist at Cashfree but not in the database (for example created
// after the backup a restore came from), then settles every unsettled order through the normal
// path (plan R4 §1.1d). Idempotent: running it twice changes nothing the second time.
// actor is recorded in the audit log.
func (s *Service) Recover(ctx context.Context, since time.Time, dryRun bool, actor string) (*RecoverReport, error) {
	rep := &RecoverReport{Errors: []string{}}
	found := map[string]*recoveredOrder{}
	var ids []string
	cursor := ""
	for {
		page, err := s.CF.Recon(ctx, since, s.now().Add(time.Minute), cursor, 1000) // end a little ahead: clocks differ
		if err != nil {
			return rep, fmt.Errorf("cashfree recon: %w", err)
		}
		for _, row := range page.Data {
			if row.Event.Type != "PAYMENT" || !strings.HasPrefix(row.Order.OrderID, "ORD_") {
				continue
			}
			rep.Scanned++
			r := found[row.Order.OrderID]
			if r == nil {
				r = &recoveredOrder{id: row.Order.OrderID, tags: row.Order.OrderTags, customer: row.Customer, amount: cashfree.Paise(row.Order.OrderAmount)}
				found[r.id] = r
				ids = append(ids, r.id)
			}
			if row.Payment.Status == cashfree.PaymentSuccess && r.success == nil {
				r.success = &cashfree.Payment{CFPaymentID: row.Payment.CFPaymentID, OrderID: r.id, PaymentStatus: cashfree.PaymentSuccess,
					PaymentAmount: row.Payment.PaymentAmount, PaymentCurrency: row.Payment.PaymentCurrency, PaymentGroup: row.Payment.PaymentGroup}
			}
		}
		if page.Cursor == "" || len(page.Data) == 0 {
			break
		}
		cursor = page.Cursor
	}

	for _, id := range ids {
		r := found[id]
		o, err := s.ByNo(ctx, id)
		missing := errors.Is(err, ErrNotFound)
		if missing || (err == nil && o.Status != StatusPaid && o.Status != StatusPaidNeedsRefund) {
			// Recon rows are only used to discover order IDs: in the sandbox (verified 2026-12-10)
			// they carry order_tags = null and payment status = null. The order and payments
			// endpoints are authoritative.
			if err := s.enrich(ctx, r, missing); err != nil {
				rep.Errors = append(rep.Errors, id+": "+err.Error())
				continue
			}
		}
		if missing {
			if dryRun {
				rep.Recovered++
				continue
			}
			o, err = s.rebuild(ctx, r, rep, actor)
		}
		if err != nil {
			rep.Errors = append(rep.Errors, id+": "+err.Error())
			continue
		}
		if r.success != nil && o.Status != StatusPaid && o.Status != StatusPaidNeedsRefund && !dryRun {
			before := o.Status
			if err := s.applySuccess(ctx, o, r.success, "reconcile"); err != nil {
				rep.Errors = append(rep.Errors, id+": "+err.Error())
				continue
			}
			s.countTransition(ctx, o, before, rep, actor)
		}
	}

	// Every unsettled order goes through the normal reconcile path.
	cur, err := s.orders().Find(ctx, bson.M{"status": bson.M{"$in": activeStatuses}})
	if err != nil {
		return rep, err
	}
	var open []Order
	if err := cur.All(ctx, &open); err != nil {
		return rep, err
	}
	for i := range open {
		if dryRun {
			continue
		}
		o := &open[i]
		before := o.Status
		if err := s.reconcile(ctx, o); err != nil {
			rep.Errors = append(rep.Errors, o.OrderNo+": "+err.Error())
			continue
		}
		s.countTransition(ctx, o, before, rep, actor)
	}
	return rep, nil
}

// enrich fills in what recon rows lack: the order's tags and customer (needed to rebuild a
// missing order) and its successful payment, if any.
func (s *Service) enrich(ctx context.Context, r *recoveredOrder, needOrder bool) error {
	if needOrder && r.tags["eventId"] == "" {
		co, err := s.CF.GetOrder(ctx, r.id)
		if err != nil {
			return fmt.Errorf("cashfree get order: %w", err)
		}
		r.tags = co.OrderTags
		if co.Customer != nil {
			c := *co.Customer
			if r.customer.CustomerEmail != "" {
				c.CustomerEmail = r.customer.CustomerEmail
			}
			if r.customer.CustomerPhone != "" {
				c.CustomerPhone = r.customer.CustomerPhone
			}
			if r.customer.CustomerName != "" {
				c.CustomerName = r.customer.CustomerName
			}
			r.customer = c
		}
		if p := cashfree.Paise(co.OrderAmount); p > 0 {
			r.amount = p
		}
	}
	if r.success == nil {
		ps, err := s.CF.GetPayments(ctx, r.id)
		if err != nil {
			return fmt.Errorf("cashfree get payments: %w", err)
		}
		for i := range ps {
			if ps[i].PaymentStatus == cashfree.PaymentSuccess {
				p := ps[i]
				r.success = &p
				break
			}
		}
	}
	return nil
}

func (s *Service) countTransition(ctx context.Context, o *Order, before string, rep *RecoverReport, actor string) {
	after, err := s.load(ctx, o.ID)
	if err != nil || after.Status == before {
		return
	}
	rep.Transitioned++
	if after.Status == StatusPaidNeedsRefund {
		rep.NeedsRefund++
	}
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: actor, Action: "order_recovered_transition", TargetType: "order", TargetID: o.ID,
		Details: bson.M{"orderNo": o.OrderNo, "from": before, "to": after.Status}})
}

// rebuild inserts an order from Cashfree data. It starts as expired (it holds no seats), so a
// successful payment then goes through the late path with its capacity check.
func (s *Service) rebuild(ctx context.Context, r *recoveredOrder, rep *RecoverReport, actor string) (*Order, error) {
	eid, err := bson.ObjectIDFromHex(r.tags["eventId"])
	if err != nil {
		return nil, errors.New("order_tags.eventId missing; cannot rebuild")
	}
	q := cashfree.Atoi(r.tags["quantity"])
	if q < 1 {
		q = 1
	}
	unit := int64(cashfree.Atoi(r.tags["unitPricePaise"]))
	if unit <= 0 || unit*int64(q) != r.amount {
		unit = r.amount / int64(q)
	}
	names := cashfree.DecodeNames(r.tags["attendeeNames"])
	uid, stub, err := s.recoverUser(ctx, r)
	if err != nil {
		return nil, err
	}
	if stub {
		rep.StubsCreated++
	}
	buyer := Buyer{Name: r.customer.CustomerName, Email: strings.ToLower(r.customer.CustomerEmail)}
	if p, err := phone.Normalize(r.customer.CustomerPhone); err == nil {
		buyer.Phone = p
	}
	for len(names) < q {
		names = append(names, buyer.Name)
	}
	names = names[:q]
	now := s.now()
	o := &Order{
		ID: bson.NewObjectID(), OrderNo: r.id, UserID: uid, EventID: eid, Quantity: q, UnitPricePaise: unit, AmountPaise: r.amount,
		Currency: "INR", Status: StatusExpired, Source: SourceRecovered, AttendeeNames: names, Buyer: buyer, EverPending: true,
		StatusHistory: []HistoryEntry{{Status: StatusExpired, At: now, Reason: "recovered_from_cashfree"}}, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := s.orders().InsertOne(ctx, o); err != nil {
		if db.IsDuplicateKey(err) {
			return s.ByNo(ctx, r.id)
		}
		return nil, err
	}
	rep.Recovered++
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: actor, Action: "order_recovered", TargetType: "order", TargetID: o.ID,
		Details: bson.M{"orderNo": o.OrderNo, "eventId": eid, "stubUser": stub}})
	return o, nil
}

// recoverUser finds the buyer: the tagged user ID, else an account with the same email, else a
// new stub account (claimable later through the normal claim flow).
func (s *Service) recoverUser(ctx context.Context, r *recoveredOrder) (bson.ObjectID, bool, error) {
	if uid, err := bson.ObjectIDFromHex(r.tags["userId"]); err == nil {
		if n, _ := s.D.Collection(db.CollUsers).CountDocuments(ctx, bson.M{"_id": uid}); n > 0 {
			return uid, false, nil
		}
	}
	return s.userByEmail(ctx, r.customer.CustomerEmail, r.customer.CustomerName, r.customer.CustomerPhone)
}

// userByEmail returns the account with this email, creating a stub (claimable later through
// the emailed claim link) when there is none. The bool reports whether a stub was created.
func (s *Service) userByEmail(ctx context.Context, rawEmail, rawName, rawPhone string) (bson.ObjectID, bool, error) {
	users := s.D.Collection(db.CollUsers)
	email := strings.ToLower(strings.TrimSpace(rawEmail))
	if email == "" {
		return bson.ObjectID{}, false, errors.New("no user and no customer email to recover")
	}
	var u struct {
		ID bson.ObjectID `bson:"_id"`
	}
	err := users.FindOne(ctx, bson.M{"email": email}).Decode(&u)
	if err == nil {
		return u.ID, false, nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return bson.ObjectID{}, false, err
	}
	name := strings.TrimSpace(rawName)
	if name == "" {
		name = email
	}
	doc := bson.M{"_id": bson.NewObjectID(), "email": email, "name": name, "createdAt": s.now(), "tokenVersion": 0,
		"isSuperAdmin": false, "canCreateEvents": false, "disabled": false, "stub": true}
	if p, err := phone.Normalize(rawPhone); err == nil {
		doc["phone"] = p
	}
	if _, err := users.InsertOne(ctx, doc); err != nil {
		if db.IsDuplicateKey(err) {
			if err := users.FindOne(ctx, bson.M{"email": email}).Decode(&u); err == nil {
				return u.ID, false, nil
			}
		}
		return bson.ObjectID{}, false, err
	}
	return doc["_id"].(bson.ObjectID), true, nil
}
