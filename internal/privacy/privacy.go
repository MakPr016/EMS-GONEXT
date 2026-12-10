// Package privacy implements account deletion (DPDP erasure; plan R3/R4 "Privacy").
//
// Deleting an account anonymises the user instead of removing the row: orders, invoices,
// receipts, revisions and audit rows keep pointing at the same ID. In one transaction it
//
//   - refuses while the person has an order awaiting payment, is the only admin of a live event,
//     or is the last active super-admin (409, with what to fix);
//   - removes them from every live event team (logged as member_removed);
//   - cancels their tickets for events that haven't ended (cancelSource account_deleted), frees
//     the seats and flags paid orders for refund (refundReason account_deleted);
//   - clears personal data from orders that never became a financial record (failed, expired,
//     cancelled) and the addresses of outbox history;
//   - replaces the email with deleted+<id>@invalid, clears name, phone, password and 2FA, disables
//     the account, revokes every session, deletes email tokens and bumps tokenVersion;
//   - queues a confirmation to the old address and writes an audit row (counts only).
//
// Kept, because they are accounting records: buyer snapshots on paid orders, invoices and
// receipts (docs/ca-review.md). Payment payloads are already redacted and expire through
// cmd/purge-payloads.
package privacy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/audit"
	"gonext/internal/auth"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/orders"
	"gonext/internal/outbox"
)

// Errors that block deletion (rendered as 409 with details).
var (
	ErrPendingOrders  = errors.New("finish or cancel your order awaiting payment first")
	ErrSoleAdmin      = errors.New("add another admin to these events first")
	ErrLastSuperAdmin = errors.New("the platform needs another active super-admin first")
	ErrGone           = errors.New("this account has already been deleted")
)

// Service deletes accounts.
type Service struct {
	D      *mongo.Database
	Client *mongo.Client
	Events *events.Service
	Now    func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Preview is what deleting the account would do (shown before the person confirms).
type Preview struct {
	UpcomingTickets int              `json:"upcomingTickets"`
	RefundTickets   int              `json:"refundTickets"` // of those, on paid orders
	PendingOrders   int              `json:"pendingOrders"`
	SoleAdminOf     []events.TeamRef `json:"soleAdminOf"`
	LastSuperAdmin  bool             `json:"lastSuperAdmin"`
	CanDelete       bool             `json:"canDelete"`
}

// Result summarises a deletion.
type Result struct {
	TicketsCancelled int `json:"ticketsCancelled"`
	OrdersFlagged    int `json:"ordersFlagged"`
	TeamsLeft        int `json:"teamsLeft"`
}

type ticketPlan struct {
	ticket orders.Ticket
	order  orders.Order
}

// upcoming returns the person's usable tickets for live events that haven't ended.
func (s *Service) upcoming(ctx context.Context, uid bson.ObjectID, now time.Time) ([]ticketPlan, error) {
	cur, err := s.D.Collection(db.CollTickets).Find(ctx, bson.M{"userId": uid, "status": "valid"})
	if err != nil {
		return nil, err
	}
	var ts []orders.Ticket
	if err := cur.All(ctx, &ts); err != nil {
		return nil, err
	}
	evs := map[bson.ObjectID]*events.Event{}
	ords := map[bson.ObjectID]*orders.Order{}
	var out []ticketPlan
	for _, t := range ts {
		e, ok := evs[t.EventID]
		if !ok {
			var ev events.Event
			if err := s.D.Collection(db.CollEvents).FindOne(ctx, bson.M{"_id": t.EventID}).Decode(&ev); err != nil {
				return nil, err
			}
			e = &ev
			evs[t.EventID] = e
		}
		if e.Deleted() || e.Status != events.StatusPublished || !e.EndsAt.After(now) {
			continue
		}
		o, ok := ords[t.OrderID]
		if !ok {
			var od orders.Order
			if err := s.D.Collection(db.CollOrders).FindOne(ctx, bson.M{"_id": t.OrderID}).Decode(&od); err != nil {
				return nil, err
			}
			o = &od
			ords[t.OrderID] = o
		}
		out = append(out, ticketPlan{ticket: t, order: *o})
	}
	return out, nil
}

func refundable(o orders.Order) bool { return o.Status == orders.StatusPaid && o.UnitPricePaise > 0 }

func (s *Service) pendingOrders(ctx context.Context, uid bson.ObjectID) (int, error) {
	n, err := s.D.Collection(db.CollOrders).CountDocuments(ctx, bson.M{"userId": uid,
		"status": bson.M{"$in": bson.A{orders.StatusCreated, orders.StatusPending}}})
	return int(n), err
}

func (s *Service) lastSuperAdmin(ctx context.Context, u *auth.User) (bool, error) {
	if !u.IsSuperAdmin || u.Disabled {
		return false, nil
	}
	n, err := s.D.Collection(db.CollUsers).CountDocuments(ctx, bson.M{"isSuperAdmin": true, "disabled": false, "anonymisedAt": nil})
	return n <= 1, err
}

func (s *Service) load(ctx context.Context, uid bson.ObjectID) (*auth.User, error) {
	var u auth.User
	if err := s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": uid}).Decode(&u); err != nil {
		return nil, err
	}
	if u.AnonymisedAt != nil {
		return nil, ErrGone
	}
	return &u, nil
}

// Preview reports what deletion would do and whether anything blocks it.
func (s *Service) Preview(ctx context.Context, uid bson.ObjectID) (*Preview, error) {
	u, err := s.load(ctx, uid)
	if err != nil {
		return nil, err
	}
	plans, err := s.upcoming(ctx, uid, s.now())
	if err != nil {
		return nil, err
	}
	p := &Preview{UpcomingTickets: len(plans)}
	for _, pl := range plans {
		if refundable(pl.order) {
			p.RefundTickets++
		}
	}
	if p.PendingOrders, err = s.pendingOrders(ctx, uid); err != nil {
		return nil, err
	}
	if p.SoleAdminOf, err = s.Events.SoleAdminOf(ctx, uid); err != nil {
		return nil, err
	}
	if p.LastSuperAdmin, err = s.lastSuperAdmin(ctx, u); err != nil {
		return nil, err
	}
	p.CanDelete = p.PendingOrders == 0 && len(p.SoleAdminOf) == 0 && !p.LastSuperAdmin
	return p, nil
}

// Delete anonymises the account. The caller has checked step-up.
func (s *Service) Delete(ctx context.Context, uid bson.ObjectID, ip string) (*Result, error) {
	var res Result
	err := db.WithTx(ctx, s.Client, func(tx context.Context) error {
		res = Result{}
		now := s.now()
		u, err := s.load(tx, uid)
		if err != nil {
			return err
		}
		if n, err := s.pendingOrders(tx, uid); err != nil {
			return err
		} else if n > 0 {
			return ErrPendingOrders
		}
		if u.IsSuperAdmin {
			// Same guard document as auth.SetSuperAdminFlags, so a concurrent demotion conflicts.
			if _, err := s.D.Collection(db.CollCounters).UpdateOne(tx, bson.M{"_id": "guard:superadmins"},
				bson.M{"$inc": bson.M{"seq": 1}}, options.UpdateOne().SetUpsert(true)); err != nil {
				return err
			}
		}

		left, err := s.Events.LeaveAllTeams(tx, events.Actor{UserID: uid, IP: ip})
		if errors.Is(err, events.ErrLastAdmin) {
			return ErrSoleAdmin
		}
		if err != nil {
			return err
		}
		res.TeamsLeft = left

		plans, err := s.upcoming(tx, uid, now)
		if err != nil {
			return err
		}
		perEvent := map[bson.ObjectID]int{}
		refundPerOrder := map[bson.ObjectID]int64{}
		for _, pl := range plans {
			r, err := s.D.Collection(db.CollTickets).UpdateOne(tx, bson.M{"_id": pl.ticket.ID, "status": "valid"},
				bson.M{"$set": bson.M{"status": "cancelled", "cancelSource": "account_deleted", "cancelledAt": now}})
			if err != nil {
				return err
			}
			if r.ModifiedCount == 0 {
				continue
			}
			res.TicketsCancelled++
			perEvent[pl.ticket.EventID]++
			if refundable(pl.order) {
				refundPerOrder[pl.order.ID] += pl.order.UnitPricePaise
			}
		}
		for oid, paise := range refundPerOrder {
			if _, err := s.D.Collection(db.CollOrders).UpdateOne(tx, bson.M{"_id": oid}, bson.A{
				bson.M{"$set": bson.M{
					"needsRefund":  true,
					"refundReason": bson.M{"$ifNull": bson.A{"$refundReason", orders.RefundAccountDeleted}},
					"refundPaise":  bson.M{"$add": bson.A{bson.M{"$ifNull": bson.A{"$refundPaise", int64(0)}}, paise}},
					"updatedAt":    now,
				}},
			}); err != nil {
				return err
			}
			res.OrdersFlagged++
		}

		// Orders that never became a financial record lose their personal data.
		deletedEmail := fmt.Sprintf("deleted+%s@invalid", uid.Hex())
		if _, err := s.D.Collection(db.CollOrders).UpdateMany(tx,
			bson.M{"userId": uid, "status": bson.M{"$in": bson.A{orders.StatusFailed, orders.StatusExpired, orders.StatusCancelled}}},
			bson.M{"$set": bson.M{"buyer": bson.M{"name": "Deleted user", "email": deletedEmail, "phone": ""}, "attendeeNames": bson.A{}}}); err != nil {
			return err
		}
		// Outbox history keeps no address; anything still pending is sent as normal.
		if _, err := s.D.Collection(db.CollOutbox).UpdateMany(tx,
			bson.M{"to": u.Email, "status": bson.M{"$ne": "pending"}},
			bson.M{"$set": bson.M{"to": deletedEmail, "payload": bson.M{}}}); err != nil {
			return err
		}
		if _, err := s.D.Collection(db.CollEmailTokens).DeleteMany(tx, bson.M{"userId": uid}); err != nil {
			return err
		}
		if _, err := auth.RevokeAllForUser(tx, s.D, uid, bson.ObjectID{}, now); err != nil {
			return err
		}
		if _, err := outbox.Enqueue(tx, s.D, outbox.Msg{Kind: "account_deleted", To: u.Email,
			DedupeKey: "account_deleted:" + uid.Hex(),
			Payload:   bson.M{"Name": u.Name, "Tickets": res.TicketsCancelled, "Refunds": res.OrdersFlagged, "path": "/"}}); err != nil {
			return err
		}
		if _, err := s.D.Collection(db.CollUsers).UpdateOne(tx, bson.M{"_id": uid, "anonymisedAt": nil}, bson.M{
			"$set": bson.M{"email": deletedEmail, "name": "Deleted user", "disabled": true, "isSuperAdmin": false,
				"canCreateEvents": false, "stub": false, "anonymisedAt": now},
			"$unset": bson.M{"phone": "", "passwordHash": "", "totpSecretEnc": "", "totpPendingSecretEnc": "",
				"totpEnabledAt": "", "totpLastStep": "", "recoveryCodeHashes": ""},
			"$inc": bson.M{"tokenVersion": 1},
		}); err != nil {
			return err
		}
		if u.IsSuperAdmin {
			if last, err := s.D.Collection(db.CollUsers).CountDocuments(tx, bson.M{"isSuperAdmin": true, "disabled": false, "anonymisedAt": nil}); err != nil {
				return err
			} else if last == 0 {
				return ErrLastSuperAdmin
			}
		}
		if err := audit.Write(tx, s.D, audit.Entry{ActorID: uid, Action: "account_deleted", TargetType: "user", TargetID: uid,
			Details: bson.M{"ticketsCancelled": res.TicketsCancelled, "ordersFlagged": res.OrdersFlagged, "teamsLeft": res.TeamsLeft}, IP: ip}); err != nil {
			return err
		}
		// Last writes: the hot event documents. Freed seats return to sale (plan R4 §2.6).
		for eid, n := range perEvent {
			if _, err := s.D.Collection(db.CollEvents).UpdateOne(tx, bson.M{"_id": eid}, bson.M{"$inc": bson.M{"soldCount": -n}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	auth.InvalidateState(uid)
	return &res, nil
}
