package stats

import (
	"context"
	"sort"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/exports"
)

// TTL is how long a dashboard is served from cache before it is recomputed.
const TTL = 60 * time.Second

// Service computes dashboards.
type Service struct {
	D      *mongo.Database
	Events *events.Service
	Now    func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// TicketCounts are tickets by status.
type TicketCounts struct {
	Valid     int64 `bson:"valid" json:"valid"`
	CheckedIn int64 `bson:"checkedIn" json:"checkedIn"`
	Cancelled int64 `bson:"cancelled" json:"cancelled"`
}

// DayPoint is one day of sales, in the event's timezone.
type DayPoint struct {
	Date         string `bson:"date" json:"date"` // YYYY-MM-DD
	Tickets      int64  `bson:"tickets" json:"tickets"`
	RevenuePaise int64  `bson:"revenuePaise" json:"revenuePaise"`
}

// HourPoint is one hour of check-ins, in the event's timezone.
type HourPoint struct {
	Hour  string `bson:"hour" json:"hour"` // YYYY-MM-DDTHH:00
	Count int64  `bson:"count" json:"count"`
}

// EventStats is one event's dashboard.
type EventStats struct {
	Capacity       int64            `bson:"capacity" json:"capacity"`
	Sold           int64            `bson:"sold" json:"sold"`
	Reserved       int64            `bson:"reserved" json:"reserved"`
	Tickets        TicketCounts     `bson:"tickets" json:"tickets"`
	RevenuePaise   int64            `bson:"revenuePaise" json:"revenuePaise"`
	RefundDuePaise int64            `bson:"refundDuePaise" json:"refundDuePaise"`
	RefundOrders   int64            `bson:"refundOrders" json:"refundOrders"`
	Orders         map[string]int64 `bson:"orders" json:"orders"`                // by status
	TicketsBySrc   map[string]int64 `bson:"ticketsBySrc" json:"ticketsBySource"` // paid tickets by order source
	Daily          []DayPoint       `bson:"daily" json:"daily"`
	Checkins       []HourPoint      `bson:"checkins" json:"checkins"`
	Invoices       map[string]int64 `bson:"invoices" json:"invoices"` // by status
	Timezone       string           `bson:"timezone" json:"timezone"`
}

// refundDue is the amount owed back on a flagged order: the voided tickets' price for a still
// paid order, else everything paid.
var refundDue = bson.M{"$cond": bson.A{
	bson.M{"$and": bson.A{bson.M{"$eq": bson.A{"$status", "paid"}}, bson.M{"$gt": bson.A{"$refundPaise", nil}}}},
	"$refundPaise", "$amountPaise",
}}

// EventStats returns the dashboard of an event (any team member; cached, see Cached).
func (s *Service) EventStats(ctx context.Context, a events.Actor, eventID bson.ObjectID) (*EventStats, Meta, error) {
	e, _, err := s.Events.Get(ctx, a, eventID)
	if err != nil {
		return nil, Meta{}, err
	}
	return Cached(ctx, s.D, "event:"+eventID.Hex(), TTL, s.now(), func(ctx context.Context) (*EventStats, error) {
		return s.computeEvent(ctx, e)
	})
}

func (s *Service) computeEvent(ctx context.Context, e *events.Event) (*EventStats, error) {
	tz := e.Timezone
	if tz == "" {
		tz = "UTC"
	}
	out := &EventStats{Capacity: int64(e.Capacity), Sold: int64(e.SoldCount), Reserved: int64(e.ReservedCount),
		Orders: map[string]int64{}, TicketsBySrc: map[string]int64{}, Invoices: map[string]int64{}, Daily: []DayPoint{}, Checkins: []HourPoint{}, Timezone: tz}
	paid := bson.M{"status": "paid"}
	cur, err := s.D.Collection(db.CollOrders).Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"eventId": e.ID}}},
		{{Key: "$facet", Value: bson.M{
			"byStatus": bson.A{bson.M{"$group": bson.M{"_id": "$status", "n": bson.M{"$sum": 1}}}},
			"revenue":  bson.A{bson.M{"$match": paid}, bson.M{"$group": bson.M{"_id": nil, "paise": bson.M{"$sum": "$amountPaise"}}}},
			"refunds": bson.A{bson.M{"$match": bson.M{"needsRefund": true}},
				bson.M{"$group": bson.M{"_id": nil, "paise": bson.M{"$sum": refundDue}, "n": bson.M{"$sum": 1}}}},
			"bySource": bson.A{bson.M{"$match": paid}, bson.M{"$group": bson.M{"_id": "$source", "n": bson.M{"$sum": "$quantity"}}}},
			"daily": bson.A{bson.M{"$match": bson.M{"status": "paid", "paidAt": bson.M{"$ne": nil}}},
				bson.M{"$group": bson.M{"_id": bson.M{"$dateToString": bson.M{"format": "%Y-%m-%d", "date": "$paidAt", "timezone": tz}},
					"tickets": bson.M{"$sum": "$quantity"}, "paise": bson.M{"$sum": "$amountPaise"}}},
				bson.M{"$sort": bson.M{"_id": 1}}},
		}}},
	})
	if err != nil {
		return nil, err
	}
	var facets []struct {
		ByStatus []struct {
			ID string `bson:"_id"`
			N  int64  `bson:"n"`
		} `bson:"byStatus"`
		Revenue []struct {
			Paise int64 `bson:"paise"`
		} `bson:"revenue"`
		Refunds []struct {
			Paise int64 `bson:"paise"`
			N     int64 `bson:"n"`
		} `bson:"refunds"`
		BySource []struct {
			ID string `bson:"_id"`
			N  int64  `bson:"n"`
		} `bson:"bySource"`
		Daily []struct {
			ID      string `bson:"_id"`
			Tickets int64  `bson:"tickets"`
			Paise   int64  `bson:"paise"`
		} `bson:"daily"`
	}
	if err := cur.All(ctx, &facets); err != nil {
		return nil, err
	}
	if len(facets) == 1 {
		f := facets[0]
		for _, x := range f.ByStatus {
			out.Orders[x.ID] = x.N
		}
		if len(f.Revenue) == 1 {
			out.RevenuePaise = f.Revenue[0].Paise
		}
		if len(f.Refunds) == 1 {
			out.RefundDuePaise, out.RefundOrders = f.Refunds[0].Paise, f.Refunds[0].N
		}
		for _, x := range f.BySource {
			out.TicketsBySrc[x.ID] = x.N
		}
		for _, x := range f.Daily {
			out.Daily = append(out.Daily, DayPoint{Date: x.ID, Tickets: x.Tickets, RevenuePaise: x.Paise})
		}
	}

	cur, err = s.D.Collection(db.CollTickets).Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"eventId": e.ID}}},
		{{Key: "$facet", Value: bson.M{
			"byStatus": bson.A{bson.M{"$group": bson.M{"_id": "$status", "n": bson.M{"$sum": 1}}}},
			"hourly": bson.A{bson.M{"$match": bson.M{"status": "checked_in", "checkedInAt": bson.M{"$ne": nil}}},
				bson.M{"$group": bson.M{"_id": bson.M{"$dateToString": bson.M{"format": "%Y-%m-%dT%H:00", "date": "$checkedInAt", "timezone": tz}},
					"n": bson.M{"$sum": 1}}},
				bson.M{"$sort": bson.M{"_id": 1}}},
		}}},
	})
	if err != nil {
		return nil, err
	}
	var tf []struct {
		ByStatus []struct {
			ID string `bson:"_id"`
			N  int64  `bson:"n"`
		} `bson:"byStatus"`
		Hourly []struct {
			ID string `bson:"_id"`
			N  int64  `bson:"n"`
		} `bson:"hourly"`
	}
	if err := cur.All(ctx, &tf); err != nil {
		return nil, err
	}
	if len(tf) == 1 {
		for _, x := range tf[0].ByStatus {
			switch x.ID {
			case "valid":
				out.Tickets.Valid = x.N
			case "checked_in":
				out.Tickets.CheckedIn = x.N
			case "cancelled":
				out.Tickets.Cancelled = x.N
			}
		}
		for _, x := range tf[0].Hourly {
			out.Checkins = append(out.Checkins, HourPoint{Hour: x.ID, Count: x.N})
		}
	}

	cur, err = s.D.Collection(db.CollInvoices).Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"eventId": e.ID}}},
		{{Key: "$group", Value: bson.M{"_id": "$status", "n": bson.M{"$sum": 1}}}},
	})
	if err != nil {
		return nil, err
	}
	var inv []struct {
		ID string `bson:"_id"`
		N  int64  `bson:"n"`
	}
	if err := cur.All(ctx, &inv); err != nil {
		return nil, err
	}
	for _, x := range inv {
		out.Invoices[x.ID] = x.N
	}
	return out, nil
}

// ---------------------------------------------------------------------------------------------
// Overview: every event the caller is on the team of
// ---------------------------------------------------------------------------------------------

// EventRow is one event in the overview.
type EventRow struct {
	ID             string    `bson:"id" json:"id"`
	Title          string    `bson:"title" json:"title"`
	Slug           string    `bson:"slug" json:"slug"`
	Status         string    `bson:"status" json:"status"`
	StartsAt       time.Time `bson:"startsAt" json:"startsAt"`
	Timezone       string    `bson:"timezone" json:"timezone"`
	Capacity       int64     `bson:"capacity" json:"capacity"`
	Sold           int64     `bson:"sold" json:"sold"`
	CheckedIn      int64     `bson:"checkedIn" json:"checkedIn"`
	RevenuePaise   int64     `bson:"revenuePaise" json:"revenuePaise"`
	RefundDuePaise int64     `bson:"refundDuePaise" json:"refundDuePaise"`
	RefundOrders   int64     `bson:"refundOrders" json:"refundOrders"`
}

// Overview is the caller's dashboard.
type Overview struct {
	Events []EventRow `bson:"events" json:"events"`
	Totals EventRow   `bson:"totals" json:"totals"`
	// Platform totals, for super-admins only.
	Platform *Platform `bson:"platform,omitempty" json:"platform,omitempty"`
}

// Platform counts the whole installation.
type Platform struct {
	Users     int64 `bson:"users" json:"users"`
	Events    int64 `bson:"events" json:"events"`
	Published int64 `bson:"published" json:"published"`
}

const overviewLimit = 500

// Overview summarises the caller's non-deleted events (all of them for a super-admin),
// upcoming first. Cached per caller.
func (s *Service) Overview(ctx context.Context, a events.Actor) (*Overview, Meta, error) {
	key := "overview:" + a.UserID.Hex()
	if a.SuperAdmin {
		key = "overview:all"
	}
	return Cached(ctx, s.D, key, TTL, s.now(), func(ctx context.Context) (*Overview, error) {
		return s.computeOverview(ctx, a)
	})
}

func (s *Service) computeOverview(ctx context.Context, a events.Actor) (*Overview, error) {
	f := bson.M{"deletedAt": nil}
	if !a.SuperAdmin {
		cur, err := s.D.Collection(db.CollEventMembers).Find(ctx, bson.M{"userId": a.UserID}, options.Find().SetProjection(bson.M{"eventId": 1}))
		if err != nil {
			return nil, err
		}
		var ms []struct {
			EventID bson.ObjectID `bson:"eventId"`
		}
		if err := cur.All(ctx, &ms); err != nil {
			return nil, err
		}
		ids := bson.A{}
		for _, m := range ms {
			ids = append(ids, m.EventID)
		}
		f["_id"] = bson.M{"$in": ids}
	}
	cur, err := s.D.Collection(db.CollEvents).Find(ctx, f, options.Find().SetProjection(bson.M{"descriptionMd": 0}).
		SetSort(bson.D{{Key: "startsAt", Value: -1}}).SetLimit(overviewLimit))
	if err != nil {
		return nil, err
	}
	var evs []events.Event
	if err := cur.All(ctx, &evs); err != nil {
		return nil, err
	}
	out := &Overview{Events: []EventRow{}}
	if len(evs) > 0 {
		ids := bson.A{}
		for _, e := range evs {
			ids = append(ids, e.ID)
		}
		money, err := groupByEvent(ctx, s.D.Collection(db.CollOrders), ids, bson.M{
			"revenue":   bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$status", "paid"}}, "$amountPaise", 0}}},
			"refundDue": bson.M{"$sum": bson.M{"$cond": bson.A{"$needsRefund", refundDue, 0}}},
			"refunds":   bson.M{"$sum": bson.M{"$cond": bson.A{"$needsRefund", 1, 0}}},
		})
		if err != nil {
			return nil, err
		}
		checked, err := groupByEvent(ctx, s.D.Collection(db.CollTickets), ids, bson.M{
			"checkedIn": bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$status", "checked_in"}}, 1, 0}}},
		})
		if err != nil {
			return nil, err
		}
		for _, e := range evs {
			m, c := money[e.ID], checked[e.ID]
			row := EventRow{ID: e.ID.Hex(), Title: e.Title, Slug: e.Slug, Status: e.Status, StartsAt: e.StartsAt, Timezone: e.Timezone,
				Capacity: int64(e.Capacity), Sold: int64(e.SoldCount), CheckedIn: c["checkedIn"],
				RevenuePaise: m["revenue"], RefundDuePaise: m["refundDue"], RefundOrders: m["refunds"]}
			out.Events = append(out.Events, row)
			out.Totals.Capacity += row.Capacity
			out.Totals.Sold += row.Sold
			out.Totals.CheckedIn += row.CheckedIn
			out.Totals.RevenuePaise += row.RevenuePaise
			out.Totals.RefundDuePaise += row.RefundDuePaise
			out.Totals.RefundOrders += row.RefundOrders
		}
		// Upcoming events first (soonest first), then past ones (most recent first).
		now := s.now()
		sort.SliceStable(out.Events, func(i, j int) bool {
			ai, aj := !out.Events[i].StartsAt.Before(now), !out.Events[j].StartsAt.Before(now)
			if ai != aj {
				return ai
			}
			if ai {
				return out.Events[i].StartsAt.Before(out.Events[j].StartsAt)
			}
			return out.Events[i].StartsAt.After(out.Events[j].StartsAt)
		})
	}
	if a.SuperAdmin {
		p := &Platform{}
		if p.Users, err = s.D.Collection(db.CollUsers).CountDocuments(ctx, bson.M{"stub": false, "anonymisedAt": nil}); err != nil {
			return nil, err
		}
		if p.Events, err = s.D.Collection(db.CollEvents).CountDocuments(ctx, bson.M{"deletedAt": nil}); err != nil {
			return nil, err
		}
		if p.Published, err = s.D.Collection(db.CollEvents).CountDocuments(ctx, bson.M{"deletedAt": nil, "status": "published"}); err != nil {
			return nil, err
		}
		out.Platform = p
	}
	return out, nil
}

func groupByEvent(ctx context.Context, coll *mongo.Collection, ids bson.A, sums bson.M) (map[bson.ObjectID]map[string]int64, error) {
	group := bson.M{"_id": "$eventId"}
	for k, v := range sums {
		group[k] = v
	}
	cur, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"eventId": bson.M{"$in": ids}}}},
		{{Key: "$group", Value: group}},
	})
	if err != nil {
		return nil, err
	}
	out := map[bson.ObjectID]map[string]int64{}
	for cur.Next(ctx) {
		var m bson.M
		if err := cur.Decode(&m); err != nil {
			return nil, err
		}
		id, _ := m["_id"].(bson.ObjectID)
		row := map[string]int64{}
		for k := range sums {
			switch v := m[k].(type) {
			case int64:
				row[k] = v
			case int32:
				row[k] = int64(v)
			case float64:
				row[k] = int64(v)
			}
		}
		out[id] = row
	}
	return out, cur.Err()
}

// ---------------------------------------------------------------------------------------------
// Refunds due: flagged orders across the caller's events
// ---------------------------------------------------------------------------------------------

// RefundRow is an order that owes money back.
type RefundRow struct {
	OrderNo      string     `json:"orderNo"`
	Status       string     `json:"status"`
	EventID      string     `json:"eventId"`
	EventTitle   string     `json:"eventTitle"`
	BuyerName    string     `json:"buyerName"`
	BuyerEmail   string     `json:"buyerEmail"`
	AmountPaise  int64      `json:"amountPaise"`
	DuePaise     int64      `json:"duePaise"`
	RefundReason string     `json:"refundReason"`
	PaymentID    string     `json:"paymentId,omitempty"`
	Source       string     `json:"source"`
	PaidAt       *time.Time `json:"paidAt,omitempty"`
}

const refundLimit = 1000

// Refunds lists orders flagged needsRefund on events the caller administers (all events for a
// super-admin), newest payment first. Refunds themselves are made by hand (out of scope).
func (s *Service) Refunds(ctx context.Context, a events.Actor) ([]RefundRow, error) {
	evs, err := exports.AdminEvents(ctx, s.D, a)
	if err != nil {
		return nil, err
	}
	out := []RefundRow{}
	if len(evs) == 0 {
		return out, nil
	}
	titles := map[bson.ObjectID]string{}
	ids := bson.A{}
	for _, e := range evs {
		titles[e.ID] = e.Title
		ids = append(ids, e.ID)
	}
	cur, err := s.D.Collection(db.CollOrders).Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"needsRefund": true, "eventId": bson.M{"$in": ids}}}},
		{{Key: "$sort", Value: bson.D{{Key: "paidAt", Value: -1}, {Key: "_id", Value: -1}}}},
		{{Key: "$limit", Value: refundLimit}},
		{{Key: "$addFields", Value: bson.M{"due": refundDue}}},
	})
	if err != nil {
		return nil, err
	}
	for cur.Next(ctx) {
		var o struct {
			OrderNo string        `bson:"orderNo"`
			Status  string        `bson:"status"`
			EventID bson.ObjectID `bson:"eventId"`
			Buyer   struct {
				Name  string `bson:"name"`
				Email string `bson:"email"`
			} `bson:"buyer"`
			Amount int64      `bson:"amountPaise"`
			Due    int64      `bson:"due"`
			Reason string     `bson:"refundReason"`
			Source string     `bson:"source"`
			PaidAt *time.Time `bson:"paidAt"`
			CF     struct {
				PaymentID string `bson:"paymentId"`
			} `bson:"cf"`
		}
		if err := cur.Decode(&o); err != nil {
			return nil, err
		}
		out = append(out, RefundRow{OrderNo: o.OrderNo, Status: o.Status, EventID: o.EventID.Hex(), EventTitle: titles[o.EventID],
			BuyerName: o.Buyer.Name, BuyerEmail: o.Buyer.Email, AmountPaise: o.Amount, DuePaise: o.Due, RefundReason: o.Reason,
			PaymentID: o.CF.PaymentID, Source: o.Source, PaidAt: o.PaidAt})
	}
	return out, cur.Err()
}
