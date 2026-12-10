// Package exports writes an event's data as CSV (orders, tickets, invoices, receipts), one
// file or a zip of all of them, for event admins (plan Phase 5).
//
//   - Cells that a spreadsheet would run as a formula (starting with = + - @, tab or CR) are
//     prefixed with an apostrophe.
//   - Rows are streamed from cursors; nothing is held in memory.
//   - Every export writes an audit row (what and for which event; no data).
//   - Money is in rupees with two decimals; times are ISO 8601 in IST (+05:30).
package exports

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/events"
)

// Kinds of export.
var Kinds = []string{"orders", "tickets", "invoices", "receipts"}

// ValidKind reports whether k is an export kind.
func ValidKind(k string) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

var ist = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// SafeCell neutralises spreadsheet formula injection.
func SafeCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func rupees(p any) string {
	n, ok := toInt64(p)
	if !ok {
		return ""
	}
	neg := ""
	if n < 0 {
		neg, n = "-", -n
	}
	return fmt.Sprintf("%s%d.%02d", neg, n/100, n%100)
}

func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int32:
		return int64(x), true
	case int:
		return int64(x), true
	case float64:
		return int64(x), true
	}
	return 0, false
}

func ts(v any) string {
	switch t := v.(type) {
	case bson.DateTime:
		return t.Time().In(ist).Format(time.RFC3339)
	case time.Time:
		return t.In(ist).Format(time.RFC3339)
	}
	return ""
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case bson.ObjectID:
		return x.Hex()
	case int64, int32, int:
		n, _ := toInt64(x)
		return strconv.FormatInt(n, 10)
	}
	return fmt.Sprint(v)
}

// get reads a dotted path from a document.
func get(m bson.M, path string) any {
	var cur any = m
	for _, k := range strings.Split(path, ".") {
		mm, ok := cur.(bson.M)
		if !ok {
			if d, ok2 := cur.(bson.D); ok2 { // nested documents may decode as bson.D
				mm = bson.M{}
				for _, e := range d {
					mm[e.Key] = e.Value
				}
			} else {
				return nil
			}
		}
		cur = mm[k]
	}
	return cur
}

type column struct {
	name string
	val  func(m bson.M) string
}

func field(name, path string) column {
	return column{name, func(m bson.M) string { return str(get(m, path)) }}
}
func money(name, path string) column {
	return column{name, func(m bson.M) string { return rupees(get(m, path)) }}
}
func when(name, path string) column {
	return column{name, func(m bson.M) string { return ts(get(m, path)) }}
}

type dataset struct {
	coll string
	sort bson.D
	cols []column
	// join adds looked-up fields to each row (by order or user), keyed into the row map.
	join func(ctx context.Context, d *mongo.Database, rows []bson.M) error
}

var datasets = map[string]dataset{
	"orders": {coll: db.CollOrders, sort: bson.D{{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}, cols: []column{
		field("order_no", "orderNo"), field("status", "status"), field("source", "source"),
		field("manual_payment", "manual.payment"),
		field("buyer_name", "buyer.name"), field("buyer_email", "buyer.email"), field("buyer_phone", "buyer.phone"),
		field("quantity", "quantity"), money("unit_price_inr", "unitPricePaise"), money("amount_inr", "amountPaise"),
		when("created_at", "createdAt"), when("paid_at", "paidAt"),
		field("needs_refund", "needsRefund"), field("refund_reason", "refundReason"),
		{"refund_due_inr", func(m bson.M) string {
			if b, _ := m["needsRefund"].(bool); !b {
				return ""
			}
			if v := get(m, "refundPaise"); v != nil && m["status"] == "paid" {
				return rupees(v)
			}
			return rupees(m["amountPaise"])
		}},
		field("cancel_reason", "cancelReason"), field("cashfree_payment_id", "cf.paymentId"), field("payment_method", "cf.method"),
		field("invoice_no", "_invoice.invoiceNo"), field("invoice_status", "_invoice.status"),
		field("receipt_no", "_receipt.receiptNo"), field("receipt_status", "_receipt.status"),
	}, join: joinDocs},
	"tickets": {coll: db.CollTickets, sort: bson.D{{Key: "createdAt", Value: 1}, {Key: "seq", Value: 1}}, cols: []column{
		field("ticket_no", "ticketNo"), field("order_no", "orderNo"), field("attendee_name", "attendeeName"), field("status", "status"),
		when("checked_in_at", "checkedInAt"), field("checked_in_by", "_checkedInBy"),
		field("cancel_source", "cancelSource"), when("cancelled_at", "cancelledAt"), field("void_reason", "voidReason"),
		field("buyer_email", "_buyerEmail"), when("issued_at", "createdAt"),
	}, join: joinTickets},
	"invoices": {coll: db.CollInvoices, sort: bson.D{{Key: "paidAt", Value: 1}, {Key: "_id", Value: 1}}, cols: []column{
		field("invoice_no", "invoiceNo"), field("status", "status"), field("fy", "fy"), field("original_fy", "originalFy"),
		field("order_no", "orderNo"), field("buyer_name", "snapshot.buyer.name"), field("buyer_email", "snapshot.buyer.email"),
		field("buyer_gstin", "snapshot.buyer.gstin"), when("paid_at", "paidAt"), when("issued_at", "issuedAt"),
		money("taxable_inr", "totals.taxablePaise"), field("gst_percent", "totals.gstPercent"), money("gst_inr", "totals.gstPaise"),
		money("total_inr", "totals.totalPaise"), field("void_reason", "voidReason"), when("voided_at", "voidedAt"),
		field("replaces_id", "replaces"), field("replaced_by_id", "replacedBy"), field("id", "_id"),
	}},
	"receipts": {coll: db.CollReceipts, sort: bson.D{{Key: "paidAt", Value: 1}, {Key: "_id", Value: 1}}, cols: []column{
		field("receipt_no", "receiptNo"), field("status", "status"), field("fy", "fy"), field("order_no", "orderNo"),
		money("amount_inr", "amountPaise"), field("reason", "reason"), field("payment_ref", "paymentRef"),
		when("paid_at", "paidAt"), when("issued_at", "issuedAt"),
	}},
}

// joinDocs attaches each order's live invoice and receipt.
func joinDocs(ctx context.Context, d *mongo.Database, rows []bson.M) error {
	ids := make([]bson.ObjectID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r["_id"].(bson.ObjectID))
	}
	for coll, key := range map[string]string{db.CollInvoices: "_invoice", db.CollReceipts: "_receipt"} {
		cur, err := d.Collection(coll).Find(ctx, bson.M{"orderId": bson.M{"$in": ids}, "status": bson.M{"$ne": "void"}},
			options.Find().SetProjection(bson.M{"orderId": 1, "status": 1, "invoiceNo": 1, "receiptNo": 1}))
		if err != nil {
			return err
		}
		byOrder := map[bson.ObjectID]bson.M{}
		for cur.Next(ctx) {
			var m bson.M
			if err := cur.Decode(&m); err != nil {
				return err
			}
			byOrder[m["orderId"].(bson.ObjectID)] = m
		}
		for _, r := range rows {
			if m, ok := byOrder[r["_id"].(bson.ObjectID)]; ok {
				r[key] = m
			}
		}
	}
	return nil
}

// joinTickets attaches the buyer's email and the name of whoever checked the ticket in.
func joinTickets(ctx context.Context, d *mongo.Database, rows []bson.M) error {
	orderIDs, userIDs := []bson.ObjectID{}, []bson.ObjectID{}
	for _, r := range rows {
		orderIDs = append(orderIDs, r["orderId"].(bson.ObjectID))
		if u, ok := r["checkedInBy"].(bson.ObjectID); ok {
			userIDs = append(userIDs, u)
		}
	}
	emails := map[bson.ObjectID]string{}
	cur, err := d.Collection(db.CollOrders).Find(ctx, bson.M{"_id": bson.M{"$in": orderIDs}}, options.Find().SetProjection(bson.M{"buyer.email": 1}))
	if err != nil {
		return err
	}
	for cur.Next(ctx) {
		var m bson.M
		if err := cur.Decode(&m); err != nil {
			return err
		}
		emails[m["_id"].(bson.ObjectID)] = str(get(m, "buyer.email"))
	}
	names := map[bson.ObjectID]string{}
	if len(userIDs) > 0 {
		cur, err := d.Collection(db.CollUsers).Find(ctx, bson.M{"_id": bson.M{"$in": userIDs}}, options.Find().SetProjection(bson.M{"name": 1}))
		if err != nil {
			return err
		}
		for cur.Next(ctx) {
			var m bson.M
			if err := cur.Decode(&m); err != nil {
				return err
			}
			names[m["_id"].(bson.ObjectID)] = str(m["name"])
		}
	}
	for _, r := range rows {
		r["_buyerEmail"] = emails[r["orderId"].(bson.ObjectID)]
		if u, ok := r["checkedInBy"].(bson.ObjectID); ok {
			r["_checkedInBy"] = names[u]
		}
	}
	return nil
}

const batch = 500

// WriteCSV streams one dataset of an event as CSV.
func WriteCSV(ctx context.Context, d *mongo.Database, eventID bson.ObjectID, kind string, w io.Writer) error {
	ds, ok := datasets[kind]
	if !ok {
		return errors.New("unknown export")
	}
	cw := csv.NewWriter(w)
	head := make([]string, len(ds.cols))
	for i, c := range ds.cols {
		head[i] = c.name
	}
	if err := cw.Write(head); err != nil {
		return err
	}
	cur, err := d.Collection(ds.coll).Find(ctx, bson.M{"eventId": eventID}, options.Find().SetSort(ds.sort).SetBatchSize(batch))
	if err != nil {
		return err
	}
	defer cur.Close(ctx)
	rows := make([]bson.M, 0, batch)
	flush := func() error {
		if len(rows) == 0 {
			return nil
		}
		if ds.join != nil {
			if err := ds.join(ctx, d, rows); err != nil {
				return err
			}
		}
		rec := make([]string, len(ds.cols))
		for _, r := range rows {
			for i, c := range ds.cols {
				rec[i] = SafeCell(c.val(r))
			}
			if err := cw.Write(rec); err != nil {
				return err
			}
		}
		rows = rows[:0]
		cw.Flush()
		return cw.Error()
	}
	for cur.Next(ctx) {
		var m bson.M
		if err := cur.Decode(&m); err != nil {
			return err
		}
		rows = append(rows, m)
		if len(rows) == batch {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

// eventSummary is event.json in an archive: the event's settings, no internal fields.
func eventSummary(e *events.Event) map[string]any {
	m := map[string]any{
		"id": e.ID.Hex(), "slug": e.Slug, "title": e.Title, "status": e.Status, "timezone": e.Timezone,
		"startsAt": e.StartsAt, "endsAt": e.EndsAt, "venue": e.Venue, "pricePaise": e.PricePaise, "capacity": e.Capacity,
		"soldCount": e.SoldCount, "reservedCount": e.ReservedCount, "version": e.Version, "deletedAt": e.DeletedAt,
	}
	return m
}

// WriteArchive writes every dataset of the given events into one zip, a folder per event
// (<slug>/orders.csv …, <slug>/event.json).
func WriteArchive(ctx context.Context, d *mongo.Database, evs []events.Event, w io.Writer) error {
	zw := zip.NewWriter(w)
	modified := time.Now()
	for i := range evs {
		e := &evs[i]
		dir := e.Slug + "/"
		f, err := zw.CreateHeader(&zip.FileHeader{Name: dir + "event.json", Method: zip.Deflate, Modified: modified})
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		if err := enc.Encode(eventSummary(e)); err != nil {
			return err
		}
		for _, k := range Kinds {
			f, err := zw.CreateHeader(&zip.FileHeader{Name: dir + k + ".csv", Method: zip.Deflate, Modified: modified})
			if err != nil {
				return err
			}
			if err := WriteCSV(ctx, d, e.ID, k, f); err != nil {
				return err
			}
		}
	}
	return zw.Close()
}

// AdminEvents lists the events a user administers (every event for a super-admin), deleted
// ones included, newest first.
func AdminEvents(ctx context.Context, d *mongo.Database, a events.Actor) ([]events.Event, error) {
	f := bson.M{}
	if !a.SuperAdmin {
		cur, err := d.Collection(db.CollEventMembers).Find(ctx, bson.M{"userId": a.UserID, "role": events.RoleAdmin},
			options.Find().SetProjection(bson.M{"eventId": 1}))
		if err != nil {
			return nil, err
		}
		var ms []struct {
			EventID bson.ObjectID `bson:"eventId"`
		}
		if err := cur.All(ctx, &ms); err != nil {
			return nil, err
		}
		ids := make([]bson.ObjectID, 0, len(ms))
		for _, m := range ms {
			ids = append(ids, m.EventID)
		}
		f["_id"] = bson.M{"$in": ids}
	}
	cur, err := d.Collection(db.CollEvents).Find(ctx, f, options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}).
		SetProjection(bson.M{"descriptionMd": 0}).SetLimit(5000))
	if err != nil {
		return nil, err
	}
	var evs []events.Event
	err = cur.All(ctx, &evs)
	return evs, err
}
