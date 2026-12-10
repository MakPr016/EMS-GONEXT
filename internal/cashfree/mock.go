package cashfree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/secure"
)

// Mock is an in-database stand-in for Cashfree (CASHFREE_MODE=mock; refused in production).
// It behaves like the real API for the calls the app makes, and Simulate produces the signed
// webhook Cashfree would send, so the full flow (including signature checks) runs locally.
//
// State lives in the cf_mock collection because in development every Go route is its own
// process.
type Mock struct {
	D      *mongo.Database
	Secret string
	Now    func() time.Time
	// FailCreate makes CreateOrder fail (tests): "definitive" → 400, "ambiguous" → timeout-like.
	FailCreate string
	// SparseRecon makes Recon rows look like the real sandbox's (verified 2026-12-10):
	// order_tags, customer_id and the payment status are null.
	SparseRecon bool
}

type mockDoc struct {
	ID          string            `bson:"_id"`
	CFOrderID   string            `bson:"cfOrderId"`
	AmountPaise int64             `bson:"amountPaise"`
	Currency    string            `bson:"currency"`
	Session     string            `bson:"session"`
	Expiry      time.Time         `bson:"expiry"`
	Tags        map[string]string `bson:"tags"`
	Customer    Customer          `bson:"customer"`
	Terminated  bool              `bson:"terminated"`
	Payments    []mockPayment     `bson:"payments"`
	CreatedAt   time.Time         `bson:"createdAt"`
}

type mockPayment struct {
	ID          string    `bson:"id"`
	Status      string    `bson:"status"`
	AmountPaise int64     `bson:"amountPaise"`
	Message     string    `bson:"message"`
	At          time.Time `bson:"at"`
}

func (m *Mock) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

// Mode is "mock".
func (m *Mock) Mode() string { return "mock" }

func (m *Mock) coll() *mongo.Collection { return m.D.Collection(db.CollCfMock) }

func (m *Mock) load(ctx context.Context, id string) (*mockDoc, error) {
	var d mockDoc
	err := m.coll().FindOne(ctx, bson.M{"_id": id}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (d *mockDoc) status(now time.Time) string {
	for _, p := range d.Payments {
		if p.Status == PaymentSuccess {
			return OrderPaid
		}
	}
	switch {
	case d.Terminated:
		return OrderTerminated
	case now.After(d.Expiry):
		return OrderExpired
	}
	return OrderActive
}

func (d *mockDoc) order(now time.Time) *Order {
	c := d.Customer
	return &Order{
		CFOrderID: FlexString(d.CFOrderID), OrderID: d.ID, OrderAmount: float64(d.AmountPaise) / 100,
		OrderCurrency: d.Currency, OrderStatus: d.status(now), PaymentSessionID: d.Session,
		OrderExpiryTime: d.Expiry.Format(time.RFC3339), OrderTags: d.Tags, Customer: &c,
	}
}

func (m *Mock) CreateOrder(ctx context.Context, r CreateOrderRequest) (*Order, error) {
	switch m.FailCreate {
	case "definitive":
		return nil, &APIError{Status: 400, Code: "order_amount_invalid", Message: "mock: rejected"}
	case "ambiguous":
		return nil, errors.New("mock: timeout")
	}
	now := m.now()
	// Mirror the real gateway's validation (verified in sandbox), so tests fail where it would.
	if err := ValidateTags(r.OrderTags); err != nil {
		return nil, &APIError{Status: 400, Code: "order_tags_invalid", Message: err.Error()}
	}
	exp := now.Add(20 * time.Minute)
	if t, ok := ParseTime(r.OrderExpiryTime); ok {
		exp = t
		if !exp.After(now.Add(15 * time.Minute)) {
			return nil, &APIError{Status: 400, Code: "order_expiry_time_invalid", Message: "order_expiry_time : Expiry time should be more than 15 min and less than 30 days"}
		}
	}
	d := mockDoc{
		ID: r.OrderID, CFOrderID: strconv.FormatInt(now.UnixNano()%1e12, 10), AmountPaise: r.AmountPaise,
		Currency: r.OrderCurrency, Session: "session_mock_" + secure.RandomToken(18), Expiry: exp,
		Tags: r.OrderTags, Customer: r.Customer, Payments: []mockPayment{}, CreatedAt: now,
	}
	if _, err := m.coll().InsertOne(ctx, d); err != nil {
		if db.IsDuplicateKey(err) {
			return nil, &APIError{Status: 409, Code: "order_already_exists", Message: "order already exists"}
		}
		return nil, err
	}
	return d.order(now), nil
}

func (m *Mock) GetOrder(ctx context.Context, id string) (*Order, error) {
	d, err := m.load(ctx, id)
	if err != nil {
		return nil, err
	}
	return d.order(m.now()), nil
}

func (m *Mock) GetPayments(ctx context.Context, id string) ([]Payment, error) {
	d, err := m.load(ctx, id)
	if err != nil {
		return nil, err
	}
	out := []Payment{}
	for _, p := range d.Payments {
		out = append(out, p.payment(d))
	}
	return out, nil
}

func (p mockPayment) payment(d *mockDoc) Payment {
	return Payment{
		CFPaymentID: FlexString(p.ID), OrderID: d.ID, PaymentStatus: p.Status, PaymentAmount: float64(p.AmountPaise) / 100,
		PaymentCurrency: d.Currency, PaymentMessage: p.Message, PaymentTime: p.At.Format(time.RFC3339), PaymentGroup: "upi",
	}
}

func (m *Mock) TerminateOrder(ctx context.Context, id string) (*Order, error) {
	d, err := m.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.status(m.now()) == OrderActive {
		if _, err := m.coll().UpdateByID(ctx, id, bson.M{"$set": bson.M{"terminated": true}}); err != nil {
			return nil, err
		}
		d.Terminated = true
	}
	return d.order(m.now()), nil
}

func (m *Mock) Recon(ctx context.Context, start, end time.Time, cursor string, limit int) (*ReconPage, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	f := bson.M{"payments.at": bson.M{"$gte": start, "$lte": end}}
	if cursor != "" {
		f["_id"] = bson.M{"$gt": cursor}
	}
	cur, err := m.coll().Find(ctx, f, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var docs []mockDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	page := &ReconPage{Limit: limit, Data: []ReconRow{}}
	for i := range docs {
		d := &docs[i]
		for _, p := range d.Payments {
			var r ReconRow
			r.Event.Type, r.Event.Status, r.Event.Amount, r.Event.Time = "PAYMENT", p.Status, float64(p.AmountPaise)/100, p.At.Format(time.RFC3339)
			r.Order.OrderID, r.Order.OrderAmount, r.Order.OrderCurrency, r.Order.OrderTags = d.ID, float64(d.AmountPaise)/100, d.Currency, d.Tags
			r.Customer = d.Customer
			r.Payment.CFPaymentID, r.Payment.Status, r.Payment.PaymentAmount = FlexString(p.ID), p.Status, float64(p.AmountPaise)/100
			r.Payment.PaymentCurrency, r.Payment.PaymentTime, r.Payment.PaymentGroup = d.Currency, p.At.Format(time.RFC3339), "upi"
			if m.SparseRecon {
				r.Order.OrderTags, r.Customer.CustomerID, r.Payment.Status = nil, "", ""
			}
			page.Data = append(page.Data, r)
		}
	}
	if len(docs) == limit {
		page.Cursor = docs[len(docs)-1].ID
	}
	return page, nil
}

// Simulated webhook delivery.
type Simulated struct {
	Body      []byte
	Timestamp string
	Signature string
	Payment   Payment
}

// Simulate records a payment attempt with the given outcome (SUCCESS, FAILED or USER_DROPPED)
// and returns the signed webhook Cashfree would send. amountPaise 0 means the order amount.
func (m *Mock) Simulate(ctx context.Context, orderID, outcome string, amountPaise int64) (*Simulated, error) {
	d, err := m.load(ctx, orderID)
	if err != nil {
		return nil, err
	}
	now := m.now()
	switch outcome {
	case PaymentSuccess:
		if st := d.status(now); st != OrderActive && st != OrderExpired && st != OrderTerminated {
			return nil, fmt.Errorf("mock: order is %s", st)
		}
	case PaymentFailed, PaymentUserDropped:
	default:
		return nil, fmt.Errorf("mock: unknown outcome %q", outcome)
	}
	if amountPaise == 0 {
		amountPaise = d.AmountPaise
	}
	msg := map[string]string{PaymentSuccess: "Transaction successful", PaymentFailed: "Payment declined by bank (simulated)",
		PaymentUserDropped: "Checkout closed (simulated)"}[outcome]
	p := mockPayment{ID: strconv.FormatInt(now.UnixNano()%1e15, 10), Status: outcome, AmountPaise: amountPaise, Message: msg, At: now}
	if _, err := m.coll().UpdateByID(ctx, orderID, bson.M{"$push": bson.M{"payments": p}}); err != nil {
		return nil, err
	}
	d.Payments = append(d.Payments, p)
	typ := map[string]string{PaymentSuccess: "PAYMENT_SUCCESS_WEBHOOK", PaymentFailed: "PAYMENT_FAILED_WEBHOOK",
		PaymentUserDropped: "PAYMENT_USER_DROPPED_WEBHOOK"}[outcome]
	body, _ := json.Marshal(map[string]any{
		"type":       typ,
		"event_time": now.Format(time.RFC3339),
		"data": map[string]any{
			"order":            map[string]any{"order_id": d.ID, "order_amount": Amount(d.AmountPaise), "order_currency": d.Currency, "order_tags": d.Tags},
			"payment":          p.payment(d),
			"customer_details": d.Customer,
		},
	})
	ts := strconv.FormatInt(now.UnixMilli(), 10)
	return &Simulated{Body: body, Timestamp: ts, Signature: Sign(m.Secret, ts, body), Payment: p.payment(d)}, nil
}
