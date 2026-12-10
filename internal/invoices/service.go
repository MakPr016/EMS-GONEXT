package invoices

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/audit"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/events"
)

var (
	ErrNotFound   = errors.New("not found")
	ErrPending    = errors.New("the invoice is being generated; try again in a few minutes")
	ErrAdminsOnly = errors.New("only event admins can do this")
)

// ValidationError is a rejected input field.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// Service serves and reissues invoices and receipts.
type Service struct {
	Client   *mongo.Client
	D        *mongo.Database
	Payments *config.Payments
	Events   *events.Service
	Now      func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Default builds a Service from the environment.
func Default() (*Service, error) {
	pc, err := config.LoadPayments()
	if err != nil {
		return nil, err
	}
	c, err := db.Client()
	if err != nil {
		return nil, err
	}
	d, err := db.DB()
	if err != nil {
		return nil, err
	}
	es, err := events.Shared()
	if err != nil {
		return nil, err
	}
	return &Service{Client: c, D: d, Payments: pc, Events: es}, nil
}

type orderRef struct {
	ID      bson.ObjectID `bson:"_id"`
	OrderNo string        `bson:"orderNo"`
	UserID  bson.ObjectID `bson:"userId"`
	EventID bson.ObjectID `bson:"eventId"`
	Buyer   Party         `bson:"buyer"`
	Refund  *string       `bson:"refundReason"`
}

func (s *Service) order(ctx context.Context, f bson.M) (*orderRef, error) {
	var o orderRef
	if err := s.D.Collection(db.CollOrders).FindOne(ctx, f).Decode(&o); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &o, nil
}

// current is the order's live (non-void) invoice.
func (s *Service) current(ctx context.Context, orderID bson.ObjectID) (*Invoice, error) {
	var inv Invoice
	err := s.D.Collection(db.CollInvoices).FindOne(ctx, bson.M{"orderId": orderID, "status": bson.M{"$ne": StatusVoid}},
		options.FindOne().SetSort(bson.D{{Key: "createdAt", Value: -1}})).Decode(&inv)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	return &inv, err
}

func numbered(inv *Invoice) (*Invoice, error) {
	if inv.Status == StatusPending {
		return nil, ErrPending
	}
	return inv, nil
}

// OwnerInvoice is the buyer's invoice for their order (404 for anyone else).
func (s *Service) OwnerInvoice(ctx context.Context, uid bson.ObjectID, orderNo string) (*Invoice, error) {
	o, err := s.order(ctx, bson.M{"orderNo": orderNo, "userId": uid})
	if err != nil {
		return nil, err
	}
	inv, err := s.current(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	return numbered(inv)
}

// ReceiptDoc is a receipt with what its PDF prints.
type ReceiptDoc struct {
	Receipt    *Receipt
	Org, Buyer Party
	EventTitle string
	ReasonText string
}

// RefundText explains a refund reason in a sentence ("… because <text>").
var RefundText = map[string]string{
	"event_cancelled":             "the event was cancelled",
	"event_deleted":               "the event was removed",
	"late_payment_no_capacity":    "the event sold out before your payment completed",
	"event_missing_after_restore": "the event is no longer available",
}

// OwnerReceipt is the buyer's receipt for a paid_needs_refund order.
func (s *Service) OwnerReceipt(ctx context.Context, uid bson.ObjectID, orderNo string) (*ReceiptDoc, error) {
	o, err := s.order(ctx, bson.M{"orderNo": orderNo, "userId": uid})
	if err != nil {
		return nil, err
	}
	var r Receipt
	if err := s.D.Collection(db.CollReceipts).FindOne(ctx, bson.M{"orderId": o.ID}).Decode(&r); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if r.Status == StatusPending {
		return nil, ErrPending
	}
	title := "the event"
	var ev struct {
		Title string `bson:"title"`
	}
	if err := s.D.Collection(db.CollEvents).FindOne(ctx, bson.M{"_id": o.EventID}).Decode(&ev); err == nil {
		title = ev.Title
	}
	org := Party{Name: s.Payments.OrgName, Address: s.Payments.OrgAddress, GSTIN: s.Payments.OrgGSTIN}
	return &ReceiptDoc{Receipt: &r, Org: org, Buyer: o.Buyer, EventTitle: title, ReasonText: RefundText[r.Reason]}, nil
}

// adminOf authorizes an event admin (or super-admin) for the order's event: non-members get
// ErrNotFound (via events), coordinators ErrAdminsOnly.
func (s *Service) adminOf(ctx context.Context, a events.Actor, orderNo string) (*orderRef, error) {
	o, err := s.order(ctx, bson.M{"orderNo": orderNo})
	if err != nil {
		return nil, err
	}
	_, role, err := s.Events.Get(ctx, a, o.EventID)
	if err != nil {
		if errors.Is(err, events.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if role != events.RoleAdmin && role != events.RoleSuperAdmin {
		return nil, ErrAdminsOnly
	}
	return o, nil
}

// TeamInvoice is the order's live invoice, for an event admin.
func (s *Service) TeamInvoice(ctx context.Context, a events.Actor, orderNo string) (*Invoice, error) {
	o, err := s.adminOf(ctx, a, orderNo)
	if err != nil {
		return nil, err
	}
	inv, err := s.current(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	return numbered(inv)
}

// RegenerateInput corrects buyer details on a reissue. Empty fields keep the old values.
type RegenerateInput struct {
	Reason       string `json:"reason"`
	BuyerName    string `json:"buyerName"`
	BuyerAddress string `json:"buyerAddress"`
	BuyerGSTIN   string `json:"buyerGstin"`
}

var gstinRE = regexp.MustCompile(`^[0-9]{2}[A-Z]{5}[0-9]{4}[A-Z][1-9A-Z]Z[0-9A-Z]$`)

func (in *RegenerateInput) clean() error {
	in.Reason = strings.TrimSpace(in.Reason)
	in.BuyerName = strings.TrimSpace(in.BuyerName)
	in.BuyerAddress = strings.TrimSpace(in.BuyerAddress)
	in.BuyerGSTIN = strings.ToUpper(strings.TrimSpace(in.BuyerGSTIN))
	switch {
	case in.Reason == "" || utf8.RuneCountInString(in.Reason) > 300:
		return &ValidationError{"reason", "Give a reason (up to 300 characters)"}
	case utf8.RuneCountInString(in.BuyerName) > 200:
		return &ValidationError{"buyerName", "Name can be at most 200 characters"}
	case utf8.RuneCountInString(in.BuyerAddress) > 400:
		return &ValidationError{"buyerAddress", "Address can be at most 400 characters"}
	case in.BuyerGSTIN != "" && !gstinRE.MatchString(in.BuyerGSTIN):
		return &ValidationError{"buyerGstin", "That isn't a valid GSTIN (15 characters, e.g. 29ABCDE1234F1Z5)"}
	}
	return nil
}

// Regenerate voids the order's live invoice and creates a replacement (status pending_number,
// numbered by the next job run). The replacement takes the financial year of the reissue date
// and records the original's (plan R4: on the CA review list). Event admins only; audited.
func (s *Service) Regenerate(ctx context.Context, a events.Actor, orderNo string, in RegenerateInput) (*Invoice, error) {
	if err := in.clean(); err != nil {
		return nil, err
	}
	o, err := s.adminOf(ctx, a, orderNo)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out Invoice
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		old, err := s.current(tx, o.ID)
		if err != nil {
			return err
		}
		next := *old
		next.ID = bson.NewObjectID()
		next.InvoiceNo, next.IssuedAt, next.VoidReason, next.VoidedAt, next.ReplacedBy = nil, nil, nil, nil, nil
		next.Status, next.CreatedAt = StatusPending, now
		fy := FY(now)
		next.FY, next.OriginalFY, next.Replaces = &fy, old.FY, &old.ID
		if in.BuyerName != "" {
			next.Snapshot.Buyer.Name = in.BuyerName
		}
		if in.BuyerAddress != "" {
			next.Snapshot.Buyer.Address = in.BuyerAddress
		}
		if in.BuyerGSTIN != "" {
			next.Snapshot.Buyer.GSTIN = in.BuyerGSTIN
		}
		r, err := s.D.Collection(db.CollInvoices).UpdateOne(tx, bson.M{"_id": old.ID, "status": old.Status},
			bson.M{"$set": bson.M{"status": StatusVoid, "voidReason": in.Reason, "voidedAt": now, "replacedBy": next.ID}})
		if err != nil {
			return err
		}
		if r.ModifiedCount != 1 {
			return errors.New("the invoice changed; try again")
		}
		if _, err := s.D.Collection(db.CollInvoices).InsertOne(tx, next); err != nil {
			return err
		}
		out = next
		return audit.Write(tx, s.D, audit.Entry{ActorID: a.UserID, Action: "invoice_regenerated", TargetType: "invoice", TargetID: next.ID,
			Details: bson.M{"orderId": o.ID, "eventId": o.EventID, "replaces": old.ID}, IP: a.IP})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
