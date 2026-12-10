package doctor

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Phase 6: the remaining cross-collection invariants, and the operational checks the daily
// cron subset runs.
func init() {
	Register(Check{Name: "records_orphans", Run: checkOrphans})
	Register(Check{Name: "ticket_states", Lite: true, Run: checkTicketStates})
	Register(Check{Name: "refund_flags", Lite: true, Run: checkRefundFlags})
	Register(Check{Name: "no_failed_jobs", Lite: true, Run: checkFailedJobs})
}

// orphanLink is "every <from> document's <field> points at an existing <to> document".
type orphanLink struct{ from, field, to string }

var orphanLinks = []orphanLink{
	{"tickets", "orderId", "orders"},
	{"tickets", "eventId", "events"},
	{"orders", "eventId", "events"},
	{"orders", "userId", "users"},
	{"invoices", "orderId", "orders"},
	{"receipts", "orderId", "orders"},
}

// checkOrphans: no ticket, order, invoice or receipt points at a missing document. (Events
// are soft-deleted and users anonymised, never removed, so any orphan is real damage.)
func checkOrphans(ctx context.Context, d *mongo.Database, _ Options) error {
	var bad []string
	for _, l := range orphanLinks {
		cur, err := d.Collection(l.from).Aggregate(ctx, mongo.Pipeline{
			{{Key: "$lookup", Value: bson.M{"from": l.to, "localField": l.field, "foreignField": "_id", "as": "x",
				"pipeline": bson.A{bson.M{"$project": bson.M{"_id": 1}}}}}},
			{{Key: "$match", Value: bson.M{"x": bson.M{"$size": 0}}}},
			{{Key: "$limit", Value: 10}},
			{{Key: "$project", Value: bson.M{"_id": 1}}},
		})
		if err != nil {
			return err
		}
		for cur.Next(ctx) {
			var m struct {
				ID bson.ObjectID `bson:"_id"`
			}
			_ = cur.Decode(&m)
			bad = append(bad, fmt.Sprintf("%s %s: %s missing from %s", l.from, m.ID.Hex(), l.field, l.to))
		}
		if err := cur.Err(); err != nil {
			return err
		}
	}
	return findings("orphaned records", bad)
}

// checkTicketStates: each ticket's fields agree with its status.
func checkTicketStates(ctx context.Context, d *mongo.Database, _ Options) error {
	rules := map[string]bson.M{
		"checked in without checkedInAt": {"status": "checked_in", "checkedInAt": nil},
		"valid but has checkedInAt":      {"status": "valid", "checkedInAt": bson.M{"$ne": nil}},
		"cancelled without cancelSource": {"status": "cancelled", "cancelSource": nil},
		"cancelled without cancelledAt":  {"status": "cancelled", "cancelledAt": nil},
	}
	return badDocs(ctx, d.Collection("tickets"), "ticketNo", rules, "inconsistent tickets")
}

// checkRefundFlags: a flagged order says why; a paid_needs_refund order is flagged.
func checkRefundFlags(ctx context.Context, d *mongo.Database, _ Options) error {
	rules := map[string]bson.M{
		"needsRefund without refundReason": {"needsRefund": true, "refundReason": nil},
		"paid_needs_refund not flagged":    {"status": "paid_needs_refund", "needsRefund": bson.M{"$ne": true}},
		"flagged but never paid":           {"needsRefund": true, "paidAt": nil},
	}
	return badDocs(ctx, d.Collection("orders"), "orderNo", rules, "inconsistent refund flags")
}

// checkFailedJobs: no background job (event notifications, cancellation fan-out) gave up.
// A failed job means attendees weren't notified or tickets weren't cancelled.
func checkFailedJobs(ctx context.Context, d *mongo.Database, _ Options) error {
	cur, err := d.Collection("jobs").Find(ctx, bson.M{"status": "failed"}, options.Find().SetLimit(20).
		SetProjection(bson.M{"kind": 1, "lastError": 1}))
	if err != nil {
		return err
	}
	var bad []string
	for cur.Next(ctx) {
		var j struct {
			ID        bson.ObjectID `bson:"_id"`
			Kind      string        `bson:"kind"`
			LastError string        `bson:"lastError"`
		}
		_ = cur.Decode(&j)
		bad = append(bad, fmt.Sprintf("%s %s: %s", j.Kind, j.ID.Hex(), j.LastError))
	}
	return findings("failed jobs", bad)
}

func badDocs(ctx context.Context, coll *mongo.Collection, label string, rules map[string]bson.M, what string) error {
	var bad []string
	for name, f := range rules {
		cur, err := coll.Find(ctx, f, options.Find().SetLimit(10).SetProjection(bson.M{label: 1}))
		if err != nil {
			return err
		}
		for cur.Next(ctx) {
			var m bson.M
			_ = cur.Decode(&m)
			bad = append(bad, fmt.Sprintf("%v: %s", m[label], name))
		}
		if err := cur.Err(); err != nil {
			return err
		}
	}
	return findings(what, bad)
}
