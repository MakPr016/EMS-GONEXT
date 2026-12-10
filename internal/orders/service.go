package orders

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/cashfree"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/logx"
	"gonext/internal/outbox"
	"gonext/internal/phone"
)

// Service implements ordering and payment settlement.
type Service struct {
	Client *mongo.Client
	D      *mongo.Database
	CF     cashfree.Client
	Cfg    *config.Payments
	AppURL string
	Now    func() time.Time
	Sender *outbox.Sender // optional: immediate confirmation emails
	// Secrets verify webhooks (current client secret, then the previous one during rotation).
	Secrets []string
}

// Default builds the Service from configuration and the shared client.
func Default() (*Service, error) {
	cfg, err := config.LoadPayments()
	if err != nil {
		return nil, err
	}
	core, err := config.LoadCore()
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
	s := &Service{Client: c, D: d, Cfg: cfg, AppURL: strings.TrimRight(core.AppURL.String(), "/"),
		Secrets: []string{cfg.CashfreeClientSecret, cfg.CashfreePrevSecret}}
	if cfg.CashfreeMode == "mock" {
		s.CF = &cashfree.Mock{D: d, Secret: cfg.CashfreeClientSecret}
	} else {
		s.CF = cashfree.NewHTTPClient(cfg)
	}
	if snd, err := outbox.DefaultSender(); err == nil {
		s.Sender = snd
	}
	return s, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) orders() *mongo.Collection { return s.D.Collection(db.CollOrders) }
func (s *Service) events() *mongo.Collection { return s.D.Collection(db.CollEvents) }

// Errors surfaced to handlers.
var (
	ErrNotFound            = errors.New("order not found")
	ErrEmailUnverified     = errors.New("confirm your email address before getting tickets")
	ErrSoldOut             = errors.New("not enough seats left")
	ErrRegistrationClosed  = errors.New("registration for this event is not open")
	ErrUserLimit           = errors.New("that's more tickets than one person can get for this event")
	ErrNotCancellable      = errors.New("this order can no longer be cancelled")
	ErrPaymentProvider     = errors.New("the payment provider is unavailable; try again in a moment")
	ErrIdempotencyMismatch = errors.New("this Idempotency-Key was already used for a different order")
)

// HoldExistsError: the user already has an unpaid order for this event.
type HoldExistsError struct{ OrderNo string }

func (e *HoldExistsError) Error() string { return "you already have an unpaid order for this event" }

// ValidationError is a field-level 422.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &ValidationError{Field: field, Message: msg} }

// NewOrderNo returns ORD_<ULID> (also the Cashfree order_id: 30 characters of [A-Z0-9_]).
func NewOrderNo(t time.Time) string {
	return "ORD_" + ulid.MustNew(ulid.Timestamp(t), ulid.DefaultEntropy()).String()
}

var idemPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,100}$`)

// CreateInput is the body of POST /api/orders.
type CreateInput struct {
	EventID       string   `json:"eventId"`
	Quantity      int      `json:"quantity"`
	AttendeeNames []string `json:"attendeeNames"`
	Phone         string   `json:"phone"`
}

type buyerUser struct {
	ID              bson.ObjectID `bson:"_id"`
	Name            string        `bson:"name"`
	Email           string        `bson:"email"`
	Phone           *string       `bson:"phone"`
	EmailVerifiedAt *time.Time    `bson:"emailVerifiedAt"`
	Disabled        bool          `bson:"disabled"`
	Anonymised      any           `bson:"anonymisedAt"`
}

func cleanName(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)), " ")
	return s
}

// Create places an order (plan §Orders 1). The order row is committed, with seats held, before
// Cashfree is called. Replaying the same Idempotency-Key returns the original order.
func (s *Service) Create(ctx context.Context, uid bson.ObjectID, idemKey string, in CreateInput) (*Order, error) {
	if !idemPattern.MatchString(idemKey) {
		return nil, invalid("idempotencyKey", "An Idempotency-Key header (8–100 characters) is required")
	}
	if o, err := s.byIdem(ctx, uid, idemKey); err != nil {
		return nil, err
	} else if o != nil {
		if o.EventID.Hex() != in.EventID || o.Quantity != in.Quantity {
			return nil, ErrIdempotencyMismatch
		}
		return o, nil
	}
	var u buyerUser
	if err := s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": uid}).Decode(&u); err != nil {
		return nil, err
	}
	if u.Disabled || u.Anonymised != nil {
		return nil, ErrNotFound
	}
	if u.EmailVerifiedAt == nil {
		return nil, ErrEmailUnverified
	}
	eid, err := bson.ObjectIDFromHex(in.EventID)
	if err != nil {
		return nil, ErrNotFound
	}
	var ev events.Event
	if err := s.events().FindOne(ctx, bson.M{"_id": eid}).Decode(&ev); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	now := s.now()
	if ev.Deleted() || ev.Status == events.StatusDraft {
		return nil, ErrNotFound
	}
	if !ev.RegistrationOpen(now) {
		return nil, ErrRegistrationClosed
	}
	q := in.Quantity
	if q < 1 || q > ev.MaxPerOrder {
		return nil, invalid("quantity", "Choose between 1 and "+strconv.Itoa(ev.MaxPerOrder)+" tickets")
	}
	names := make([]string, q)
	for i := 0; i < q; i++ {
		n := ""
		if i < len(in.AttendeeNames) {
			n = cleanName(in.AttendeeNames[i])
		}
		if n == "" {
			n = u.Name
		}
		if utf8.RuneCountInString(n) > 200 {
			return nil, invalid("attendeeNames", "Attendee names can be at most 200 characters")
		}
		names[i] = n
	}
	if len(in.AttendeeNames) > q {
		return nil, invalid("attendeeNames", "One name per ticket")
	}
	ph := strings.TrimSpace(in.Phone)
	if ph == "" && u.Phone != nil {
		ph = *u.Phone
	}
	if ph != "" {
		if ph, err = phone.Normalize(ph); err != nil {
			return nil, invalid("phone", "Enter a valid mobile number")
		}
	} else if ev.PricePaise > 0 {
		return nil, invalid("phone", "A mobile number is needed for payment")
	}
	// Fast path: a friendly answer when an unpaid order already exists.
	if o, err := s.activeHold(ctx, uid, eid, now); err != nil {
		return nil, err
	} else if o != nil {
		return nil, &HoldExistsError{OrderNo: o.OrderNo}
	}

	key := idemKey
	o := &Order{
		ID: bson.NewObjectID(), OrderNo: NewOrderNo(now), UserID: uid, EventID: eid, Quantity: q,
		UnitPricePaise: ev.PricePaise, AmountPaise: ev.PricePaise * int64(q), Currency: "INR", Status: StatusCreated,
		Source: SourceWeb, IdempotencyKey: &key, AttendeeNames: names, Buyer: Buyer{Name: u.Name, Email: u.Email, Phone: ph},
		StatusHistory: []HistoryEntry{{Status: StatusCreated, At: now}}, CreatedAt: now, UpdatedAt: now,
	}
	hold := now.Add(s.Cfg.Hold + s.Cfg.HoldGrace)
	o.HoldExpiresAt = &hold

	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		// (a) Active holds, (b) the per-person limit, (c) the order, (d) last: the seat hold on
		// the event document. Concurrent orders for the event conflict on (d), and the retried
		// transaction re-counts (a) and (b) against a fresh snapshot.
		n, err := s.orders().CountDocuments(tx, bson.M{"userId": uid, "eventId": eid, "status": bson.M{"$in": activeStatuses}})
		if err != nil {
			return err
		}
		if n >= int64(s.Cfg.MaxActiveHolds) {
			var h Order
			_ = s.orders().FindOne(tx, bson.M{"userId": uid, "eventId": eid, "status": bson.M{"$in": activeStatuses}}).Decode(&h)
			return &HoldExistsError{OrderNo: h.OrderNo}
		}
		held, err := s.ticketsHeldOrOwned(tx, uid, eid)
		if err != nil {
			return err
		}
		if held+q > ev.MaxPerUser {
			return ErrUserLimit
		}
		if _, err := s.orders().InsertOne(tx, o); err != nil {
			return err
		}
		res, err := s.events().UpdateOne(tx, bson.M{
			"_id": eid, "status": events.StatusPublished, "deletedAt": nil,
			"$expr": bson.M{"$lte": bson.A{bson.M{"$add": bson.A{"$soldCount", "$reservedCount", q}}, "$capacity"}},
		}, bson.M{"$inc": bson.M{"reservedCount": q}})
		if err != nil {
			return err
		}
		if res.MatchedCount == 0 {
			var cur events.Event
			if err := s.events().FindOne(tx, bson.M{"_id": eid}).Decode(&cur); err == nil && cur.Status == events.StatusPublished && !cur.Deleted() {
				return ErrSoldOut
			}
			return ErrRegistrationClosed
		}
		return nil
	})
	if err != nil {
		if db.IsDuplicateKey(err) {
			if o2, err2 := s.byIdem(ctx, uid, idemKey); err2 == nil && o2 != nil {
				return o2, nil
			}
		}
		return nil, err
	}

	if o.AmountPaise == 0 {
		// Free: settle immediately (if this crashes, the reconcile job finishes it).
		if err := s.settleSuccess(ctx, o, "free", "free"); err != nil {
			return nil, err
		}
		return s.load(ctx, o.ID)
	}
	return s.startPayment(ctx, o, &ev)
}

func (s *Service) byIdem(ctx context.Context, uid bson.ObjectID, key string) (*Order, error) {
	var o Order
	err := s.orders().FindOne(ctx, bson.M{"userId": uid, "idempotencyKey": key}).Decode(&o)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (s *Service) activeHold(ctx context.Context, uid, eid bson.ObjectID, now time.Time) (*Order, error) {
	var o Order
	err := s.orders().FindOne(ctx, bson.M{"userId": uid, "eventId": eid, "status": bson.M{"$in": activeStatuses}}).Decode(&o)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return &o, err
}

// ticketsHeldOrOwned sums the user's tickets for the event across held and paid orders.
func (s *Service) ticketsHeldOrOwned(ctx context.Context, uid, eid bson.ObjectID) (int, error) {
	cur, err := s.orders().Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"userId": uid, "eventId": eid, "status": bson.M{"$in": bson.A{StatusCreated, StatusPending, StatusPaid}}}}},
		{{Key: "$group", Value: bson.M{"_id": nil, "n": bson.M{"$sum": "$quantity"}}}},
	})
	if err != nil {
		return 0, err
	}
	var r []struct {
		N int `bson:"n"`
	}
	if err := cur.All(ctx, &r); err != nil || len(r) == 0 {
		return 0, err
	}
	// Tickets later cancelled by an admin no longer count.
	cancelled, err := s.D.Collection(db.CollTickets).CountDocuments(ctx, bson.M{"userId": uid, "eventId": eid, "status": "cancelled"})
	if err != nil {
		return 0, err
	}
	return r[0].N - int(cancelled), nil
}

func (s *Service) load(ctx context.Context, id bson.ObjectID) (*Order, error) {
	var o Order
	if err := s.orders().FindOne(ctx, bson.M{"_id": id}).Decode(&o); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &o, nil
}

// ByNo loads an order by number.
func (s *Service) ByNo(ctx context.Context, orderNo string) (*Order, error) {
	var o Order
	if err := s.orders().FindOne(ctx, bson.M{"orderNo": orderNo}).Decode(&o); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &o, nil
}

// cashfreePhone formats an E.164 number the way Cashfree expects: 10 digits for India,
// "+<digits>" otherwise.
func cashfreePhone(e164 string) string {
	if strings.HasPrefix(e164, "+91") && len(e164) == 13 {
		return e164[3:]
	}
	return e164
}

// orderTags carry what is needed to rebuild the order after a database restore (plan 1.1d).
// Tag values must be ASCII without quotes (see cashfree.ValidateTags), so names are encoded.
func orderTags(o *Order) map[string]string {
	return map[string]string{
		"eventId":        o.EventID.Hex(),
		"userId":         o.UserID.Hex(),
		"quantity":       strconv.Itoa(o.Quantity),
		"unitPricePaise": strconv.FormatInt(o.UnitPricePaise, 10),
		"attendeeNames":  cashfree.EncodeNames(o.AttendeeNames),
		"schemaV":        "2",
	}
}

// startPayment creates the Cashfree order (outside any transaction) and moves the order to
// pending. A definitive refusal fails the order and releases its seats; an ambiguous error
// (timeout, 5xx) leaves it created for the reconcile job, which asks Cashfree what happened.
func (s *Service) startPayment(ctx context.Context, o *Order, ev *events.Event) (*Order, error) {
	now := s.now()
	cfExp := now.Add(s.Cfg.Hold)
	req := cashfree.CreateOrderRequest{
		OrderID: o.OrderNo, AmountPaise: o.AmountPaise, OrderAmount: cashfree.Amount(o.AmountPaise), OrderCurrency: "INR",
		Customer: cashfree.Customer{
			CustomerID: o.UserID.Hex(), CustomerEmail: o.Buyer.Email, CustomerPhone: cashfreePhone(o.Buyer.Phone),
			CustomerName: cashfree.Truncate(padName(o.Buyer.Name), 100),
		},
		Meta:            &cashfree.OrderMeta{ReturnURL: s.AppURL + "/orders/" + o.OrderNo},
		OrderExpiryTime: cfExp.Format(time.RFC3339),
		OrderNote:       cashfree.Truncate(padName(ev.Title), 200),
		OrderTags:       orderTags(o),
	}
	if strings.HasPrefix(s.AppURL, "https://") {
		req.Meta.NotifyURL = s.AppURL + "/api/payments/cashfree/webhook"
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	cfo, err := s.CF.CreateOrder(cctx, req)
	cancel()
	var ae *cashfree.APIError
	if errors.As(err, &ae) && ae.Code == "order_already_exists" {
		cfo, err = s.CF.GetOrder(ctx, o.OrderNo)
	}
	s.logEvent(ctx, "api", "create_order", o.OrderNo, cfo, err, "")
	switch {
	case err == nil:
		if err := s.markPending(ctx, o, cfo, cfExp); err != nil {
			return nil, err
		}
	case cashfree.Definitive(err):
		logx.L(ctx).Error("cashfree refused order", "orderNo", o.OrderNo, "err", err)
		if _, err := s.release(ctx, o, StatusFailed, "cashfree_create_refused"); err != nil {
			return nil, err
		}
	default:
		logx.L(ctx).Warn("cashfree create ambiguous; reconcile will resolve", "orderNo", o.OrderNo, "err", err)
	}
	return s.load(ctx, o.ID)
}

// padName meets Cashfree's 3-character minimum for names and notes.
func padName(s string) string {
	for utf8.RuneCountInString(s) < 3 {
		s += "."
	}
	return s
}

// markPending records the Cashfree order and moves created → pending.
func (s *Service) markPending(ctx context.Context, o *Order, cfo *cashfree.Order, cfExp time.Time) error {
	now := s.now()
	if t, ok := cashfree.ParseTime(cfo.OrderExpiryTime); ok {
		cfExp = t
	}
	hold := cfExp.Add(s.Cfg.HoldGrace)
	_, err := s.orders().UpdateOne(ctx, bson.M{"_id": o.ID, "status": StatusCreated}, bson.M{
		"$set": bson.M{"status": StatusPending, "everPending": true, "cf.paymentSessionId": cfo.PaymentSessionID,
			"cf.cfOrderId": string(cfo.CFOrderID), "cfExpiresAt": cfExp, "holdExpiresAt": hold, "updatedAt": now},
		"$push": bson.M{"statusHistory": HistoryEntry{Status: StatusPending, At: now}},
	})
	return err
}

// ListMine lists the caller's orders, newest first.
func (s *Service) ListMine(ctx context.Context, uid bson.ObjectID) ([]Order, error) {
	cur, err := s.orders().Find(ctx, bson.M{"userId": uid}, options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}).SetLimit(200))
	if err != nil {
		return nil, err
	}
	out := []Order{}
	return out, cur.All(ctx, &out)
}

// Owned loads an order owned by uid (anything else is ErrNotFound: existence never leaks).
func (s *Service) Owned(ctx context.Context, uid bson.ObjectID, orderNo string) (*Order, error) {
	o, err := s.ByNo(ctx, orderNo)
	if err != nil {
		return nil, err
	}
	if o.UserID != uid {
		return nil, ErrNotFound
	}
	return o, nil
}
