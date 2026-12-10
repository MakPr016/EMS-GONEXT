package events

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/jobs"
	"gonext/internal/outbox"
)

// Job kinds.
const (
	JobNotifyChanged = "notify_event_changed"
	JobCancelFanout  = "cancel_event_fanout"
)

// FanoutBatch is the number of tickets handled per batch transaction.
const FanoutBatch = 300

// Ticket statuses and cancel sources (the tickets collection arrives in Phase 4; the fan-out
// is written against its planned shape).
const (
	TicketValid             = "valid"
	TicketCancelled         = "cancelled"
	CancelSourceEventFanout = "event_fanout"
)

// CancelPendingOrders is phase 1 of the cancel fan-out: terminate the event's unpaid
// payment-gateway orders and cancel them (plan R4 §1.3b). Set by internal/orders, which depends
// on this package (not the other way round). Nil means there are no orders to handle (tests).
var CancelPendingOrders func(ctx context.Context, eventID bson.ObjectID, reason string) error

func init() {
	jobs.Register(JobNotifyChanged, jobs.Handler{Total: countValidTickets, Batch: notifyChangedBatch})
	jobs.Register(JobCancelFanout, jobs.Handler{Prepare: cancelPrepare, Total: countValidTickets, Batch: cancelFanoutBatch})
}

func cancelPrepare(ctx context.Context, d *mongo.Database, j *jobs.Job) error {
	if CancelPendingOrders == nil {
		return nil
	}
	id, err := jobEventID(j)
	if err != nil {
		return err
	}
	reason, _ := j.Payload["reason"].(string)
	if reason != ReasonEventDeleted {
		reason = ReasonEventCancelled
	}
	return CancelPendingOrders(ctx, id, reason)
}

func jobEventID(j *jobs.Job) (bson.ObjectID, error) {
	id, ok := j.Payload["eventId"].(bson.ObjectID)
	if !ok {
		return id, fmt.Errorf("job %s: payload.eventId missing", j.ID.Hex())
	}
	return id, nil
}

func countValidTickets(ctx context.Context, d *mongo.Database, j *jobs.Job) (int64, error) {
	id, err := jobEventID(j)
	if err != nil {
		return 0, err
	}
	return d.Collection(db.CollTickets).CountDocuments(ctx, bson.M{"eventId": id, "status": TicketValid})
}

type ticketRef struct {
	ID      bson.ObjectID `bson:"_id"`
	OrderID bson.ObjectID `bson:"orderId"`
	UserID  bson.ObjectID `bson:"userId"`
}

// nextTickets reads the next batch of valid tickets after the job's cursor.
func nextTickets(tx context.Context, d *mongo.Database, eventID bson.ObjectID, cursor any) ([]ticketRef, error) {
	f := bson.M{"eventId": eventID, "status": TicketValid}
	if c, ok := cursor.(bson.ObjectID); ok {
		f["_id"] = bson.M{"$gt": c}
	}
	cur, err := d.Collection(db.CollTickets).Find(tx, f, options.Find().
		SetSort(bson.D{{Key: "_id", Value: 1}}).SetLimit(FanoutBatch).
		SetProjection(bson.M{"orderId": 1, "userId": 1}))
	if err != nil {
		return nil, err
	}
	var ts []ticketRef
	return ts, cur.All(tx, &ts)
}

type recipient struct {
	ID    bson.ObjectID `bson:"_id"`
	Name  string        `bson:"name"`
	Email string        `bson:"email"`
}

// recipients loads the ticket holders of a batch (anonymised accounts are skipped).
func recipients(tx context.Context, d *mongo.Database, ts []ticketRef) ([]recipient, error) {
	seen := map[bson.ObjectID]bool{}
	ids := []bson.ObjectID{}
	for _, t := range ts {
		if !seen[t.UserID] {
			seen[t.UserID] = true
			ids = append(ids, t.UserID)
		}
	}
	cur, err := d.Collection(db.CollUsers).Find(tx, bson.M{"_id": bson.M{"$in": ids}, "anonymisedAt": nil},
		options.Find().SetProjection(bson.M{"name": 1, "email": 1}))
	if err != nil {
		return nil, err
	}
	var rs []recipient
	return rs, cur.All(tx, &rs)
}

// WhenText formats the event start for emails, e.g. "Sat, 20 Dec 2026, 6:30 pm IST".
func WhenText(e *Event) string {
	return e.StartsAt.In(e.Location()).Format("Mon, 2 Jan 2006, 3:04 pm MST")
}

func whereText(e *Event) string {
	switch {
	case e.Venue != nil && e.Venue.Address != "":
		return e.Venue.Name + ", " + e.Venue.Address
	case e.Venue != nil:
		return e.Venue.Name
	case e.OnlineURL != nil:
		return "online (the link is on your ticket)"
	}
	return ""
}

// notifyChangedBatch emails ticket holders the event's current details, one email per person
// per job (dedupe key <jobId>:<userId>). Stops early if the event is no longer published: the
// cancellation sends its own email.
func notifyChangedBatch(tx context.Context, d *mongo.Database, j *jobs.Job) (jobs.BatchResult, error) {
	id, err := jobEventID(j)
	if err != nil {
		return jobs.BatchResult{}, err
	}
	var e Event
	if err := d.Collection(db.CollEvents).FindOne(tx, bson.M{"_id": id}).Decode(&e); err != nil {
		return jobs.BatchResult{}, err
	}
	if e.Status != StatusPublished || e.Deleted() {
		return jobs.BatchResult{Cursor: j.Cursor, Done: true}, nil
	}
	ts, err := nextTickets(tx, d, id, j.Cursor)
	if err != nil || len(ts) == 0 {
		return jobs.BatchResult{Cursor: j.Cursor, Done: err == nil}, err
	}
	rs, err := recipients(tx, d, ts)
	if err != nil {
		return jobs.BatchResult{}, err
	}
	for _, r := range rs {
		if _, err := outbox.Enqueue(tx, d, outbox.Msg{
			Kind: "event_changed", To: r.Email, DedupeKey: j.ID.Hex() + ":" + r.ID.Hex(),
			Payload: bson.M{"Name": r.Name, "Title": e.Title, "When": WhenText(&e), "Where": whereText(&e), "path": "/events/" + e.Slug},
		}); err != nil {
			return jobs.BatchResult{}, err
		}
	}
	return jobs.BatchResult{Cursor: ts[len(ts)-1].ID, Processed: int64(len(ts)), Done: len(ts) < FanoutBatch}, nil
}

// cancelFanoutBatch cancels a batch of the event's valid tickets (cancelSource event_fanout;
// soldCount is left unchanged as the historical record), flags their paid orders for refund,
// and emails each holder once.
//
// Phase 1 (cancelPrepare) has already terminated and cancelled the event's unpaid orders.
func cancelFanoutBatch(tx context.Context, d *mongo.Database, j *jobs.Job) (jobs.BatchResult, error) {
	id, err := jobEventID(j)
	if err != nil {
		return jobs.BatchResult{}, err
	}
	reason, _ := j.Payload["reason"].(string)
	if reason != ReasonEventCancelled && reason != ReasonEventDeleted {
		reason = ReasonEventCancelled
	}
	var e Event
	if err := d.Collection(db.CollEvents).FindOne(tx, bson.M{"_id": id}).Decode(&e); err != nil {
		return jobs.BatchResult{}, err
	}
	ts, err := nextTickets(tx, d, id, j.Cursor)
	if err != nil || len(ts) == 0 {
		return jobs.BatchResult{Cursor: j.Cursor, Done: err == nil}, err
	}
	now := time.Now().UTC()
	ticketIDs := make([]bson.ObjectID, 0, len(ts))
	orderSeen := map[bson.ObjectID]bool{}
	orderIDs := []bson.ObjectID{}
	for _, t := range ts {
		ticketIDs = append(ticketIDs, t.ID)
		if !t.OrderID.IsZero() && !orderSeen[t.OrderID] {
			orderSeen[t.OrderID] = true
			orderIDs = append(orderIDs, t.OrderID)
		}
	}
	if _, err := d.Collection(db.CollTickets).UpdateMany(tx,
		bson.M{"_id": bson.M{"$in": ticketIDs}, "status": TicketValid},
		bson.M{"$set": bson.M{"status": TicketCancelled, "cancelSource": CancelSourceEventFanout, "cancelledAt": now}}); err != nil {
		return jobs.BatchResult{}, err
	}
	if len(orderIDs) > 0 {
		if _, err := d.Collection(db.CollOrders).UpdateMany(tx,
			bson.M{"_id": bson.M{"$in": orderIDs}, "status": "paid", "amountPaise": bson.M{"$gt": 0}, "needsRefund": bson.M{"$ne": true}},
			bson.M{"$set": bson.M{"needsRefund": true, "refundReason": reason, "updatedAt": now}}); err != nil {
			return jobs.BatchResult{}, err
		}
	}
	rs, err := recipients(tx, d, ts)
	if err != nil {
		return jobs.BatchResult{}, err
	}
	path := "/events/" + e.Slug
	if reason == ReasonEventDeleted {
		path = "/" // a deleted event has no public page; Phase 4 links to the ticket list
	}
	note := ""
	if e.CancelReason != nil {
		note = *e.CancelReason
	} else if e.DeleteReason != nil {
		note = *e.DeleteReason
	}
	for _, r := range rs {
		if _, err := outbox.Enqueue(tx, d, outbox.Msg{
			Kind: "event_cancelled", To: r.Email, DedupeKey: j.ID.Hex() + ":" + r.ID.Hex(),
			Payload: bson.M{"Name": r.Name, "Title": e.Title, "When": WhenText(&e), "Reason": note, "path": path},
		}); err != nil {
			return jobs.BatchResult{}, err
		}
	}
	return jobs.BatchResult{Cursor: ts[len(ts)-1].ID, Processed: int64(len(ts)), Done: len(ts) < FanoutBatch}, nil
}
