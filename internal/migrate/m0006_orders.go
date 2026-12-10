package migrate

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// m0006_orders (Phase 3): orders, the append-only payment log, tickets (issued when an order is
// paid; check-in arrives in Phase 4), invoices and receipts (created unnumbered; numbering is
// Phase 5), and the dev-only store of the mock payment gateway.
//
// Partial unique indexes keep "no value yet" out of uniqueness: invoice and receipt numbers are
// absent (not null) until assigned, and an idempotency key is optional.
func init() {
	AppRole.Privileges = append(AppRole.Privileges, Privilege{Collection: "cf_mock", Actions: actRW})
	register(Migration{
		Version: 6,
		Name:    "orders",
		Kind:    KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			for _, c := range m0006Collections {
				if err := EnsureCollection(ctx, m, c); err != nil {
					return err
				}
			}
			if m.SkipRoles {
				return nil
			}
			return RoleUpsert(ctx, m, AppRole)
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			var errs []error
			for _, c := range m0006Collections {
				errs = append(errs, VerifyCollection(ctx, m.DB, c))
			}
			if !m.SkipRoles {
				errs = append(errs, VerifyRole(ctx, m.DB, AppRole))
			}
			return errors.Join(errs...)
		},
	})
}

var (
	paiseType   = bson.M{"bsonType": "long", "minimum": 0}
	posInt      = bson.M{"bsonType": intType, "minimum": 1}
	orderStatus = bson.A{"created", "pending", "paid", "failed", "cancelled", "expired", "paid_needs_refund"}
	docStatus   = bson.A{"pending_number", "issued", "void"}
	strNum      = bson.M{"$type": "string"}
)

var m0006Collections = []CollectionSpec{
	{
		Name: "orders",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"orderNo", "userId", "eventId", "quantity", "unitPricePaise", "amountPaise", "currency",
				"status", "source", "attendeeNames", "needsRefund", "createdAt", "updatedAt"},
			"properties": bson.M{
				"orderNo":        bson.M{"bsonType": "string", "pattern": "^ORD_[0-9A-Z]{26}$"},
				"userId":         objectIDType,
				"eventId":        objectIDType,
				"quantity":       posInt,
				"unitPricePaise": paiseType,
				"amountPaise":    paiseType,
				"currency":       bson.M{"enum": bson.A{"INR"}},
				"status":         bson.M{"enum": orderStatus},
				"source":         bson.M{"enum": bson.A{"web", "admin", "recovered"}},
				"idempotencyKey": bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 100},
				"attendeeNames":  stringArray,
				"needsRefund":    boolType,
				"refundReason":   nullableStr,
				"buyer":          nullableObject,
				"cf":             nullableObject,
				"holdExpiresAt":  nullableDate,
				"cfExpiresAt":    nullableDate,
				"everPending":    boolType,
				"statusHistory":  bson.M{"bsonType": "array"},
				"paidAt":         nullableDate,
				"cancelReason":   nullableStr,
				"createdAt":      dateType,
				"updatedAt":      dateType,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "orders_no_unique", Keys: bson.D{{Key: "orderNo", Value: 1}}, Unique: true},
			{Name: "orders_idem_unique", Keys: bson.D{{Key: "userId", Value: 1}, {Key: "idempotencyKey", Value: 1}}, Unique: true,
				Partial: bson.M{"idempotencyKey": strNum}},
			{Name: "orders_user_event_status", Keys: bson.D{{Key: "userId", Value: 1}, {Key: "eventId", Value: 1}, {Key: "status", Value: 1}}},
			{Name: "orders_event_created", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "createdAt", Value: 1}}},
			{Name: "orders_event_status", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "status", Value: 1}}},
			{Name: "orders_status_hold", Keys: bson.D{{Key: "status", Value: 1}, {Key: "holdExpiresAt", Value: 1}}},
			{Name: "orders_needs_refund", Keys: bson.D{{Key: "needsRefund", Value: 1}}, Partial: bson.M{"needsRefund": true}},
			{Name: "orders_user_created", Keys: bson.D{{Key: "userId", Value: 1}, {Key: "createdAt", Value: -1}}},
		},
	},
	{
		// Append-only (app role: find + insert). Payloads are stored with customer contact details
		// removed; retention is enforced by cmd/purge-payloads (Phase 7).
		Name: "payment_events",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"source", "type", "signatureValid", "receivedAt", "schemaV"},
			"properties": bson.M{
				"orderNo":        nullableStr,
				"source":         bson.M{"enum": bson.A{"webhook", "api", "reconcile", "mock"}},
				"type":           strType,
				"rawPayload":     nullableObject,
				"signatureValid": boolType,
				"reason":         nullableStr,
				"cfPaymentId":    nullableStr,
				"ip":             nullableStr,
				"receivedAt":     dateType,
				"schemaV":        bson.M{"bsonType": intType, "minimum": 1},
			},
		}},
		Indexes: []IndexSpec{
			{Name: "payment_events_order", Keys: bson.D{{Key: "orderNo", Value: 1}}},
			{Name: "payment_events_received", Keys: bson.D{{Key: "receivedAt", Value: 1}}},
			// A forged event can never block the genuine one: only signature-valid webhook rows
			// take part in uniqueness.
			{Name: "payment_events_webhook_unique", Keys: bson.D{{Key: "cfPaymentId", Value: 1}, {Key: "type", Value: 1}}, Unique: true,
				Partial: bson.M{"signatureValid": true, "source": "webhook", "cfPaymentId": strNum}},
		},
	},
	{
		Name: "tickets",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"ticketNo", "orderId", "seq", "eventId", "userId", "attendeeName", "qrSecret", "status", "createdAt"},
			"properties": bson.M{
				"ticketNo":     bson.M{"bsonType": "string", "pattern": "^T[0-9A-Z]{12}$"},
				"orderId":      objectIDType,
				"orderNo":      strType,
				"seq":          posInt,
				"eventId":      objectIDType,
				"userId":       objectIDType,
				"attendeeName": bson.M{"bsonType": "string", "maxLength": 200},
				"qrSecret":     strType,
				"status":       bson.M{"enum": bson.A{"valid", "checked_in", "cancelled"}},
				"checkedInAt":  nullableDate,
				"checkedInBy":  nullableOID,
				"cancelSource": bson.M{"enum": bson.A{"admin_void", "event_fanout", "account_deleted", nil}},
				"cancelledAt":  nullableDate,
				"createdAt":    dateType,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "tickets_no_unique", Keys: bson.D{{Key: "ticketNo", Value: 1}}, Unique: true},
			{Name: "tickets_order_seq_unique", Keys: bson.D{{Key: "orderId", Value: 1}, {Key: "seq", Value: 1}}, Unique: true},
			{Name: "tickets_event_status", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "status", Value: 1}}},
			{Name: "tickets_event_checkin", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "checkedInAt", Value: 1}}},
			{Name: "tickets_user", Keys: bson.D{{Key: "userId", Value: 1}}},
		},
	},
	{
		Name: "invoices",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"status", "orderId", "eventId", "userId", "paidAt", "snapshot", "lines", "totals", "createdAt"},
			"properties": bson.M{
				"invoiceNo":  strType,
				"status":     bson.M{"enum": docStatus},
				"paidAt":     dateType,
				"fy":         nullableStr,
				"originalFy": nullableStr,
				"orderId":    objectIDType,
				"orderNo":    strType,
				"eventId":    objectIDType,
				"userId":     objectIDType,
				"snapshot":   bson.M{"bsonType": "object"},
				"lines":      bson.M{"bsonType": "array"},
				"totals":     bson.M{"bsonType": "object"},
				"voidReason": nullableStr,
				"replacedBy": nullableOID,
				"replaces":   nullableOID,
				"createdAt":  dateType,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "invoices_no_unique", Keys: bson.D{{Key: "invoiceNo", Value: 1}}, Unique: true, Partial: bson.M{"invoiceNo": strNum}},
			{Name: "invoices_order", Keys: bson.D{{Key: "orderId", Value: 1}}},
			{Name: "invoices_event", Keys: bson.D{{Key: "eventId", Value: 1}}},
			{Name: "invoices_numbering", Keys: bson.D{{Key: "status", Value: 1}, {Key: "paidAt", Value: 1}, {Key: "_id", Value: 1}}},
		},
	},
	{
		// A receipt (not a tax invoice) for money received that must be refunded.
		Name: "receipts",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"status", "orderId", "eventId", "userId", "amountPaise", "reason", "paidAt", "createdAt"},
			"properties": bson.M{
				"receiptNo":   strType,
				"status":      bson.M{"enum": bson.A{"pending_number", "issued"}},
				"fy":          nullableStr,
				"orderId":     objectIDType,
				"orderNo":     strType,
				"eventId":     objectIDType,
				"userId":      objectIDType,
				"amountPaise": paiseType,
				"paymentRef":  nullableStr,
				"reason":      strType,
				"paidAt":      dateType,
				"createdAt":   dateType,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "receipts_no_unique", Keys: bson.D{{Key: "receiptNo", Value: 1}}, Unique: true, Partial: bson.M{"receiptNo": strNum}},
			{Name: "receipts_order", Keys: bson.D{{Key: "orderId", Value: 1}}},
			{Name: "receipts_numbering", Keys: bson.D{{Key: "status", Value: 1}, {Key: "paidAt", Value: 1}, {Key: "_id", Value: 1}}},
		},
	},
	// State of the mock payment gateway (CASHFREE_MODE=mock, never in production). Kept in the
	// database because in development every Go route runs as its own process.
	{Name: "cf_mock"},
}
