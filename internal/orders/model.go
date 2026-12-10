// Package orders creates and settles ticket orders through Cashfree (plan Phase 3).
//
// Core rules:
//   - The order row is written before any call to Cashfree, and every status change and every
//     Cashfree payload is recorded (orders.statusHistory, payment_events).
//   - No external call happens inside a transaction.
//   - Every transition is a conditional update on the current status, so concurrent paths
//     (webhook, page poll, cron, owner cancel) settle an order exactly once.
//
// State machine (plan R3/R4):
//
//	created ─► pending ──(SUCCESS)──────────────────────────► paid
//	   │          │  (failed / dropped attempts: logged, stay pending)
//	   │          ├──(owner cancel, after a Cashfree re-check)──► cancelled ─┐
//	   │          ├──(Cashfree order terminated, no success)─────► failed ────┤
//	   └──────────┴──(hold expired, after a Cashfree re-check)───► expired ───┤
//	                                                                          │ late SUCCESS
//	                                    event open and seats left ───────────┴──► paid
//	                 no seats / event cancelled / event deleted ─────────────────► paid_needs_refund
package orders

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Order statuses.
const (
	StatusCreated         = "created"
	StatusPending         = "pending"
	StatusPaid            = "paid"
	StatusFailed          = "failed"
	StatusCancelled       = "cancelled"
	StatusExpired         = "expired"
	StatusPaidNeedsRefund = "paid_needs_refund"
)

// Refund reasons (orders.refundReason).
const (
	RefundEventCancelled   = "event_cancelled"
	RefundEventDeleted     = "event_deleted"
	RefundNoCapacity       = "late_payment_no_capacity"
	RefundEventMissing     = "event_missing_after_restore"
	RefundAccountDeleted   = "account_deleted"
	RefundTicketVoided     = "ticket_voided"
	ReasonCancelledByBuyer = "cancelled_by_buyer"
)

// Sources.
const (
	SourceWeb       = "web"
	SourceAdmin     = "admin"
	SourceRecovered = "recovered"
)

// Active statuses hold seats (reservedCount).
var activeStatuses = bson.A{StatusCreated, StatusPending}

// Closed statuses can still be paid late.
var lateStatuses = bson.A{StatusExpired, StatusCancelled, StatusFailed}

// Buyer is the snapshot of the buyer at order time.
type Buyer struct {
	Name  string `bson:"name" json:"name"`
	Email string `bson:"email" json:"email"`
	Phone string `bson:"phone" json:"phone,omitempty"`
}

// Attempt is the last failed or abandoned payment attempt.
type Attempt struct {
	Status  string    `bson:"status" json:"status"`
	At      time.Time `bson:"at" json:"at"`
	Message string    `bson:"message" json:"message,omitempty"`
}

// CF holds the Cashfree side of an order.
type CF struct {
	PaymentSessionID string     `bson:"paymentSessionId,omitempty"`
	CFOrderID        string     `bson:"cfOrderId,omitempty"`
	PaymentID        string     `bson:"paymentId,omitempty"`
	Method           string     `bson:"method,omitempty"`
	LastAttempt      *Attempt   `bson:"lastAttempt,omitempty"`
	LastCheckedAt    *time.Time `bson:"lastCheckedAt,omitempty"`
}

// HistoryEntry is one status change.
type HistoryEntry struct {
	Status string    `bson:"status"`
	At     time.Time `bson:"at"`
	Reason string    `bson:"reason,omitempty"`
}

// Order is an orders document.
type Order struct {
	ID             bson.ObjectID  `bson:"_id"`
	OrderNo        string         `bson:"orderNo"`
	UserID         bson.ObjectID  `bson:"userId"`
	EventID        bson.ObjectID  `bson:"eventId"`
	Quantity       int            `bson:"quantity"`
	UnitPricePaise int64          `bson:"unitPricePaise"`
	AmountPaise    int64          `bson:"amountPaise"`
	Currency       string         `bson:"currency"`
	Status         string         `bson:"status"`
	Source         string         `bson:"source"`
	IdempotencyKey *string        `bson:"idempotencyKey,omitempty"`
	AttendeeNames  []string       `bson:"attendeeNames"`
	NeedsRefund    bool           `bson:"needsRefund"`
	RefundReason   *string        `bson:"refundReason,omitempty"`
	Buyer          Buyer          `bson:"buyer"`
	CF             CF             `bson:"cf"`
	HoldExpiresAt  *time.Time     `bson:"holdExpiresAt,omitempty"`
	CFExpiresAt    *time.Time     `bson:"cfExpiresAt,omitempty"`
	EverPending    bool           `bson:"everPending"`
	StatusHistory  []HistoryEntry `bson:"statusHistory"`
	PaidAt         *time.Time     `bson:"paidAt,omitempty"`
	CancelReason   *string        `bson:"cancelReason,omitempty"`
	CreatedAt      time.Time      `bson:"createdAt"`
	UpdatedAt      time.Time      `bson:"updatedAt"`
}

// Ticket is a tickets document (check-in arrives in Phase 4).
type Ticket struct {
	ID           bson.ObjectID  `bson:"_id"`
	TicketNo     string         `bson:"ticketNo"`
	OrderID      bson.ObjectID  `bson:"orderId"`
	OrderNo      string         `bson:"orderNo"`
	Seq          int            `bson:"seq"`
	EventID      bson.ObjectID  `bson:"eventId"`
	UserID       bson.ObjectID  `bson:"userId"`
	AttendeeName string         `bson:"attendeeName"`
	QRSecret     string         `bson:"qrSecret"`
	Status       string         `bson:"status"`
	CheckedInAt  *time.Time     `bson:"checkedInAt,omitempty"`
	CheckedInBy  *bson.ObjectID `bson:"checkedInBy,omitempty"`
	CancelSource *string        `bson:"cancelSource,omitempty"`
	CancelledAt  *time.Time     `bson:"cancelledAt,omitempty"`
	CreatedAt    time.Time      `bson:"createdAt"`
}
