// Package invoices numbers, renders and reissues tax invoices and payment receipts (plan
// Phase 5).
//
// Documents are created unnumbered (status pending_number) inside the payment transaction, so
// the hot path never touches a counter. The assign_invoice_numbers cron job numbers them later,
// under a lease (one writer), in (paidAt, _id) order, gap-free per Indian financial year:
// INV/2026-27/000123 and RCPT/2026-27/000001.
//
// Settle window: only documents with paidAt at least SettleWindow old are numbered, so numbers
// follow paidAt order for every document that committed within that window. A document that
// commits later than that (rare) is numbered after one with a later paidAt (accepted and
// documented, plan R4 §2.2).
package invoices

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Document statuses.
const (
	StatusPending = "pending_number"
	StatusIssued  = "issued"
	StatusVoid    = "void"
)

// SettleWindow is how old a document's paidAt must be before it is numbered.
const SettleWindow = 2 * time.Minute

// Party is an organisation or buyer on an invoice.
type Party struct {
	Name    string `bson:"name" json:"name"`
	Address string `bson:"address,omitempty" json:"address,omitempty"`
	GSTIN   string `bson:"gstin,omitempty" json:"gstin,omitempty"`
	Email   string `bson:"email,omitempty" json:"email,omitempty"`
	Phone   string `bson:"phone,omitempty" json:"phone,omitempty"`
}

// EventSnap is the event as printed on an invoice.
type EventSnap struct {
	Title    string    `bson:"title" json:"title"`
	StartsAt time.Time `bson:"startsAt" json:"startsAt"`
	Timezone string    `bson:"timezone" json:"timezone"`
	Venue    string    `bson:"venue" json:"venue"`
}

// Snapshot freezes everything printed on the invoice at payment time.
type Snapshot struct {
	Org   Party     `bson:"org" json:"org"`
	Buyer Party     `bson:"buyer" json:"buyer"`
	Event EventSnap `bson:"event" json:"event"`
}

// Line is an invoice line.
type Line struct {
	Description string `bson:"description" json:"description"`
	Quantity    int    `bson:"quantity" json:"quantity"`
	UnitPaise   int64  `bson:"unitPaise" json:"unitPaise"`
	AmountPaise int64  `bson:"amountPaise" json:"amountPaise"`
}

// Totals are the invoice totals. Prices include GST (pending CA review).
type Totals struct {
	TotalPaise       int64 `bson:"totalPaise" json:"totalPaise"`
	TaxablePaise     int64 `bson:"taxablePaise" json:"taxablePaise"`
	GSTPercent       int64 `bson:"gstPercent" json:"gstPercent"`
	GSTPaise         int64 `bson:"gstPaise" json:"gstPaise"`
	PriceIncludesGST bool  `bson:"priceIncludesGst" json:"priceIncludesGst"`
}

// Invoice is an invoices document.
type Invoice struct {
	ID         bson.ObjectID  `bson:"_id"`
	InvoiceNo  *string        `bson:"invoiceNo,omitempty"`
	Status     string         `bson:"status"`
	PaidAt     time.Time      `bson:"paidAt"`
	FY         *string        `bson:"fy,omitempty"`
	OriginalFY *string        `bson:"originalFy,omitempty"`
	OrderID    bson.ObjectID  `bson:"orderId"`
	OrderNo    string         `bson:"orderNo"`
	EventID    bson.ObjectID  `bson:"eventId"`
	UserID     bson.ObjectID  `bson:"userId"`
	Snapshot   Snapshot       `bson:"snapshot"`
	Lines      []Line         `bson:"lines"`
	Totals     Totals         `bson:"totals"`
	VoidReason *string        `bson:"voidReason,omitempty"`
	VoidedAt   *time.Time     `bson:"voidedAt,omitempty"`
	ReplacedBy *bson.ObjectID `bson:"replacedBy,omitempty"`
	Replaces   *bson.ObjectID `bson:"replaces,omitempty"`
	IssuedAt   *time.Time     `bson:"issuedAt,omitempty"`
	CreatedAt  time.Time      `bson:"createdAt"`
}

// Receipt is a receipts document: money received that must be refunded. Not a tax invoice.
type Receipt struct {
	ID          bson.ObjectID `bson:"_id"`
	ReceiptNo   *string       `bson:"receiptNo,omitempty"`
	Status      string        `bson:"status"`
	FY          *string       `bson:"fy,omitempty"`
	OrderID     bson.ObjectID `bson:"orderId"`
	OrderNo     string        `bson:"orderNo"`
	EventID     bson.ObjectID `bson:"eventId"`
	UserID      bson.ObjectID `bson:"userId"`
	AmountPaise int64         `bson:"amountPaise"`
	PaymentRef  *string       `bson:"paymentRef,omitempty"`
	Reason      string        `bson:"reason"`
	PaidAt      time.Time     `bson:"paidAt"`
	IssuedAt    *time.Time    `bson:"issuedAt,omitempty"`
	CreatedAt   time.Time     `bson:"createdAt"`
}

var ist = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// FY is the Indian financial year containing t, in IST: April 1 00:00 IST starts a new year.
// 2026-03-31 23:59 IST → "2025-26"; 2026-04-01 00:01 IST → "2026-27".
func FY(t time.Time) string {
	l := t.In(ist)
	y := l.Year()
	if l.Month() < time.April {
		y--
	}
	return yearPair(y)
}

func yearPair(y int) string {
	return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006") + "-" + time.Date(y+1, 1, 1, 0, 0, 0, 0, time.UTC).Format("06")
}
