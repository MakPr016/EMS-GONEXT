package doctor

import (
	"context"
	"fmt"
	"os"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Phase 3 invariants: seat counters match orders and tickets, settled orders are complete, and
// nothing is stuck pending.
func init() {
	Register(Check{Name: "event_reserved_count", Lite: true, Run: checkReserved})
	Register(Check{Name: "event_sold_count", Run: checkSold})
	Register(Check{Name: "paid_orders_complete", Run: checkPaidOrders})
	Register(Check{Name: "no_stuck_pending", Lite: true, Run: checkStuckPending})
}

type evCounters struct {
	ID            bson.ObjectID `bson:"_id"`
	Status        string        `bson:"status"`
	DeletedAt     *time.Time    `bson:"deletedAt"`
	SoldCount     int           `bson:"soldCount"`
	ReservedCount int           `bson:"reservedCount"`
}

func allEventCounters(ctx context.Context, d *mongo.Database) ([]evCounters, error) {
	cur, err := d.Collection("events").Find(ctx, bson.M{}, options.Find().SetProjection(bson.M{"status": 1, "deletedAt": 1, "soldCount": 1, "reservedCount": 1}))
	if err != nil {
		return nil, err
	}
	var evs []evCounters
	return evs, cur.All(ctx, &evs)
}

func sumBy(ctx context.Context, coll *mongo.Collection, match bson.M, sum any) (map[bson.ObjectID]int, error) {
	cur, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: match}},
		{{Key: "$group", Value: bson.M{"_id": "$eventId", "n": bson.M{"$sum": sum}}}},
	})
	if err != nil {
		return nil, err
	}
	out := map[bson.ObjectID]int{}
	for cur.Next(ctx) {
		var g struct {
			ID bson.ObjectID `bson:"_id"`
			N  int           `bson:"n"`
		}
		if err := cur.Decode(&g); err != nil {
			return nil, err
		}
		out[g.ID] = g.N
	}
	return out, cur.Err()
}

// checkReserved: reservedCount equals the seats of the event's created/pending orders.
func checkReserved(ctx context.Context, d *mongo.Database, _ Options) error {
	held, err := sumBy(ctx, d.Collection("orders"), bson.M{"status": bson.M{"$in": bson.A{"created", "pending"}}}, "$quantity")
	if err != nil {
		return err
	}
	evs, err := allEventCounters(ctx, d)
	if err != nil {
		return err
	}
	var bad []string
	for _, e := range evs {
		if e.ReservedCount != held[e.ID] {
			bad = append(bad, fmt.Sprintf("event %s reservedCount %d, held %d", e.ID.Hex(), e.ReservedCount, held[e.ID]))
		}
	}
	return findings("reserved-seat mismatches", bad)
}

// checkSold: an open event's soldCount equals its valid or checked-in tickets; a cancelled or
// deleted event's soldCount is frozen at the tickets ever issued minus those freed by an admin
// void or an account deletion (plan R4 §2.6).
func checkSold(ctx context.Context, d *mongo.Database, _ Options) error {
	tc := d.Collection("tickets")
	live, err := sumBy(ctx, tc, bson.M{"status": bson.M{"$in": bson.A{"valid", "checked_in"}}}, 1)
	if err != nil {
		return err
	}
	all, err := sumBy(ctx, tc, bson.M{}, 1)
	if err != nil {
		return err
	}
	freed, err := sumBy(ctx, tc, bson.M{"cancelSource": bson.M{"$in": bson.A{"admin_void", "account_deleted"}}}, 1)
	if err != nil {
		return err
	}
	evs, err := allEventCounters(ctx, d)
	if err != nil {
		return err
	}
	var bad []string
	for _, e := range evs {
		want := live[e.ID]
		if e.DeletedAt != nil || e.Status == "cancelled" {
			want = all[e.ID] - freed[e.ID]
		}
		if e.SoldCount != want {
			bad = append(bad, fmt.Sprintf("event %s soldCount %d, tickets say %d", e.ID.Hex(), e.SoldCount, want))
		}
	}
	return findings("sold-seat mismatches", bad)
}

// checkPaidOrders: a paid order has exactly `quantity` tickets and, when it cost money (or is a
// complimentary admin issue with INVOICE_COMPLIMENTARY=true), an invoice; a paid_needs_refund
// order has no tickets and a receipt.
func checkPaidOrders(ctx context.Context, d *mongo.Database, _ Options) error {
	complimentary := os.Getenv("INVOICE_COMPLIMENTARY") == "true"
	cur, err := d.Collection("orders").Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"status": bson.M{"$in": bson.A{"paid", "paid_needs_refund"}}}}},
		{{Key: "$lookup", Value: bson.M{"from": "tickets", "localField": "_id", "foreignField": "orderId", "as": "t",
			"pipeline": bson.A{bson.M{"$project": bson.M{"_id": 1}}}}}},
		{{Key: "$lookup", Value: bson.M{"from": "invoices", "localField": "_id", "foreignField": "orderId", "as": "i",
			"pipeline": bson.A{bson.M{"$match": bson.M{"status": bson.M{"$ne": "void"}}}, bson.M{"$project": bson.M{"_id": 1}}}}}},
		{{Key: "$lookup", Value: bson.M{"from": "receipts", "localField": "_id", "foreignField": "orderId", "as": "r",
			"pipeline": bson.A{bson.M{"$project": bson.M{"_id": 1}}}}}},
		{{Key: "$project", Value: bson.M{"orderNo": 1, "status": 1, "quantity": 1, "amountPaise": 1, "source": 1,
			"tickets": bson.M{"$size": "$t"}, "invoices": bson.M{"$size": "$i"}, "receipts": bson.M{"$size": "$r"}}}},
	})
	if err != nil {
		return err
	}
	var bad []string
	for cur.Next(ctx) {
		var o struct {
			OrderNo  string `bson:"orderNo"`
			Status   string `bson:"status"`
			Quantity int    `bson:"quantity"`
			Amount   int64  `bson:"amountPaise"`
			Source   string `bson:"source"`
			Tickets  int    `bson:"tickets"`
			Invoices int    `bson:"invoices"`
			Receipts int    `bson:"receipts"`
		}
		if err := cur.Decode(&o); err != nil {
			return err
		}
		if o.Status == "paid_needs_refund" {
			if o.Tickets != 0 || o.Receipts != 1 {
				bad = append(bad, fmt.Sprintf("%s (needs refund): %d tickets, %d receipts", o.OrderNo, o.Tickets, o.Receipts))
			}
			continue
		}
		wantInvoice := o.Amount > 0 || (o.Source == "admin" && complimentary)
		if o.Tickets != o.Quantity || (wantInvoice && o.Invoices != 1) || (!wantInvoice && o.Invoices != 0) {
			bad = append(bad, fmt.Sprintf("%s: %d/%d tickets, %d invoices", o.OrderNo, o.Tickets, o.Quantity, o.Invoices))
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	return findings("incomplete settled orders", bad)
}

// checkStuckPending: no order stays unsettled 30 minutes past its hold (the expire job should
// have settled it; this usually means Cashfree is unreachable).
func checkStuckPending(ctx context.Context, d *mongo.Database, _ Options) error {
	cur, err := d.Collection("orders").Find(ctx, bson.M{"status": bson.M{"$in": bson.A{"created", "pending"}},
		"holdExpiresAt": bson.M{"$lt": time.Now().Add(-30 * time.Minute)}},
		options.Find().SetProjection(bson.M{"orderNo": 1}).SetLimit(50))
	if err != nil {
		return err
	}
	var bad []string
	for cur.Next(ctx) {
		var o struct {
			OrderNo string `bson:"orderNo"`
		}
		_ = cur.Decode(&o)
		bad = append(bad, o.OrderNo)
	}
	return findings("orders stuck pending", bad)
}
