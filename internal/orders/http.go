package orders

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/httpx"
	"gonext/internal/logx"
	"gonext/internal/maintenance"
	"gonext/internal/ratelimit"
)

// Route rate limits (per client IP); per-user limits are applied in the handlers.
var (
	LimitCreate  = httpx.Limit(ratelimit.Rule{Bucket: "order_create", Limit: 30, Window: 10 * time.Minute})
	LimitRead    = httpx.Limit(ratelimit.Rule{Bucket: "order_read", Limit: 240, Window: time.Minute})
	LimitVerify  = httpx.Limit(ratelimit.Rule{Bucket: "order_verify", Limit: 60, Window: time.Minute})
	LimitWebhook = httpx.Limit(ratelimit.Rule{Bucket: "webhook", Limit: 600, Window: time.Minute})
)

var (
	sharedMu  sync.Mutex
	sharedSvc *Service
)

// Shared returns the process-wide Service (built on first use; failures are retried).
func Shared() (*Service, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedSvc != nil {
		return sharedSvc, nil
	}
	s, err := Default()
	if err != nil {
		return nil, err
	}
	sharedSvc = s
	return s, nil
}

func service(ctx context.Context) (*Service, error) {
	s, err := Shared()
	if err != nil {
		logx.L(ctx).Error("orders unavailable", "err", err)
		return nil, httpx.Err(http.StatusServiceUnavailable, "payments_unavailable", "Ticketing is not configured")
	}
	return s, nil
}

func init() {
	// Event cancellation and deletion terminate the event's unpaid Cashfree orders before the
	// fan-out cancels tickets (plan R4 §1.3b).
	events.CancelPendingOrders = func(ctx context.Context, eventID bson.ObjectID, reason string) error {
		s, err := Shared()
		if err != nil {
			return err
		}
		return s.CancelEventOrders(ctx, eventID, reason)
	}
}

// MapError converts service errors to API errors.
func MapError(err error) error {
	var ve *ValidationError
	var he *HoldExistsError
	var ae *httpx.APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return ae
	case errors.As(err, &ve):
		e := httpx.Err(http.StatusUnprocessableEntity, "invalid", ve.Message)
		e.Field = ve.Field
		return e
	case errors.As(err, &he):
		e := httpx.Err(http.StatusConflict, "hold_exists", "You already have an unpaid order for this event: "+he.OrderNo)
		e.Field = he.OrderNo
		return e
	case errors.Is(err, ErrNotFound):
		return httpx.ErrNotFound
	case errors.Is(err, ErrEmailUnverified):
		return httpx.Err(http.StatusForbidden, "email_unverified", ErrEmailUnverified.Error())
	case errors.Is(err, ErrSoldOut):
		return httpx.Err(http.StatusConflict, "sold_out", ErrSoldOut.Error())
	case errors.Is(err, ErrRegistrationClosed):
		return httpx.Err(http.StatusConflict, "registration_closed", ErrRegistrationClosed.Error())
	case errors.Is(err, ErrUserLimit):
		return httpx.Err(http.StatusConflict, "per_person_limit", ErrUserLimit.Error())
	case errors.Is(err, ErrNotCancellable):
		return httpx.Err(http.StatusConflict, "not_cancellable", ErrNotCancellable.Error())
	case errors.Is(err, ErrPaymentProvider):
		return httpx.Err(http.StatusServiceUnavailable, "payment_provider", ErrPaymentProvider.Error())
	case errors.Is(err, ErrIdempotencyMismatch):
		return httpx.Err(http.StatusUnprocessableEntity, "idempotency_mismatch", ErrIdempotencyMismatch.Error())
	case errors.Is(err, ErrAdminsOnly):
		return httpx.Err(http.StatusForbidden, "insufficient_role", ErrAdminsOnly.Error())
	}
	return events.MapError(err)
}

// ---------------------------------------------------------------------------------------------
// Views
// ---------------------------------------------------------------------------------------------

// EventRef is the event as shown on an order.
type EventRef struct {
	ID        string        `json:"id"`
	Slug      string        `json:"slug"`
	Title     string        `json:"title"`
	StartsAt  time.Time     `json:"startsAt"`
	EndsAt    time.Time     `json:"endsAt"`
	Timezone  string        `json:"timezone"`
	Venue     *events.Venue `json:"venue"`
	OnlineURL string        `json:"onlineUrl,omitempty"`
	Status    string        `json:"status"`
	Removed   bool          `json:"removed"`
}

// TicketView is a ticket on its order.
type TicketView struct {
	TicketNo     string `json:"ticketNo"`
	AttendeeName string `json:"attendeeName"`
	Status       string `json:"status"`
}

// DocRef is the state of an order's invoice or receipt: pending_number ("being generated")
// or issued, with its number.
type DocRef struct {
	Status string `json:"status"`
	Number string `json:"number,omitempty"`
}

// docRef finds the order's live invoice (or receipt) in coll.
func (s *Service) docRef(ctx context.Context, coll, noField string, orderID bson.ObjectID) *DocRef {
	var doc bson.M
	err := s.D.Collection(coll).FindOne(ctx, bson.M{"orderId": orderID, "status": bson.M{"$ne": "void"}},
		options.FindOne().SetSort(bson.D{{Key: "createdAt", Value: -1}})).Decode(&doc)
	if err != nil {
		return nil
	}
	ref := &DocRef{}
	ref.Status, _ = doc["status"].(string)
	ref.Number, _ = doc[noField].(string)
	return ref
}

// View is an order as its owner sees it.
type View struct {
	OrderNo          string       `json:"orderNo"`
	Status           string       `json:"status"`
	Quantity         int          `json:"quantity"`
	UnitPricePaise   int64        `json:"unitPricePaise"`
	AmountPaise      int64        `json:"amountPaise"`
	Currency         string       `json:"currency"`
	AttendeeNames    []string     `json:"attendeeNames"`
	CreatedAt        time.Time    `json:"createdAt"`
	PaidAt           *time.Time   `json:"paidAt,omitempty"`
	HoldExpiresAt    *time.Time   `json:"holdExpiresAt,omitempty"`
	NeedsRefund      bool         `json:"needsRefund"`
	RefundReason     string       `json:"refundReason,omitempty"`
	CancelReason     string       `json:"cancelReason,omitempty"`
	PaymentMode      string       `json:"paymentMode"`
	PaymentSessionID string       `json:"paymentSessionId,omitempty"`
	LastAttempt      *Attempt     `json:"lastAttempt,omitempty"`
	Event            *EventRef    `json:"event"`
	Tickets          []TicketView `json:"tickets"`
	Invoice          *DocRef      `json:"invoice,omitempty"`
	Receipt          *DocRef      `json:"receipt,omitempty"`
	Maintenance      bool         `json:"maintenance,omitempty"`
}

func (s *Service) view(ctx context.Context, o *Order) (*View, error) {
	v := &View{
		OrderNo: o.OrderNo, Status: o.Status, Quantity: o.Quantity, UnitPricePaise: o.UnitPricePaise, AmountPaise: o.AmountPaise,
		Currency: o.Currency, AttendeeNames: o.AttendeeNames, CreatedAt: o.CreatedAt, PaidAt: o.PaidAt, NeedsRefund: o.NeedsRefund,
		PaymentMode: s.CF.Mode(), LastAttempt: o.CF.LastAttempt, Tickets: []TicketView{},
	}
	if o.Status == StatusPending || o.Status == StatusCreated {
		v.HoldExpiresAt = o.HoldExpiresAt
		v.PaymentSessionID = o.CF.PaymentSessionID
	}
	if o.RefundReason != nil {
		v.RefundReason = *o.RefundReason
	}
	if o.CancelReason != nil {
		v.CancelReason = *o.CancelReason
	}
	var ev events.Event
	if err := s.events().FindOne(ctx, bson.M{"_id": o.EventID}).Decode(&ev); err == nil {
		v.Event = &EventRef{ID: ev.ID.Hex(), Slug: ev.Slug, Title: ev.Title, StartsAt: ev.StartsAt, EndsAt: ev.EndsAt,
			Timezone: ev.Timezone, Venue: ev.Venue, Status: ev.Status, Removed: ev.Deleted()}
	}
	cur, err := s.D.Collection(db.CollTickets).Find(ctx, bson.M{"orderId": o.ID}, options.Find().SetSort(bson.D{{Key: "seq", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var ts []Ticket
	if err := cur.All(ctx, &ts); err != nil {
		return nil, err
	}
	hasValid := false
	for _, t := range ts {
		v.Tickets = append(v.Tickets, TicketView{TicketNo: t.TicketNo, AttendeeName: t.AttendeeName, Status: t.Status})
		if t.Status == "valid" || t.Status == "checked_in" {
			hasValid = true
		}
	}
	if o.Status == StatusPaid || o.Status == StatusPaidNeedsRefund {
		v.Invoice = s.docRef(ctx, db.CollInvoices, "invoiceNo", o.ID)
		v.Receipt = s.docRef(ctx, db.CollReceipts, "receiptNo", o.ID)
	}
	// The online link is for ticket holders only.
	if hasValid && v.Event != nil && !v.Event.Removed && ev.OnlineURL != nil {
		v.Event.OnlineURL = *ev.OnlineURL
	}
	return v, nil
}

// ListItem is a row of "my orders".
type ListItem struct {
	OrderNo     string    `json:"orderNo"`
	Status      string    `json:"status"`
	Quantity    int       `json:"quantity"`
	AmountPaise int64     `json:"amountPaise"`
	NeedsRefund bool      `json:"needsRefund"`
	CreatedAt   time.Time `json:"createdAt"`
	EventTitle  string    `json:"eventTitle"`
	EventSlug   string    `json:"eventSlug"`
	StartsAt    time.Time `json:"startsAt"`
	Timezone    string    `json:"timezone"`
}

// ---------------------------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------------------------

func principal(r *http.Request) (*auth.Principal, error) {
	return auth.Authenticate(r, auth.AuthOptions{})
}

func clientIP(r *http.Request) string {
	if cfg, err := config.LoadCore(); err == nil {
		return httpx.ClientIP(r, cfg.TrustedProxies).String()
	}
	return ""
}

func userLimit(ctx context.Context, s *Service, bucket string, limit int, window time.Duration, uid bson.ObjectID) error {
	if !ratelimit.Hit(ctx, s.D, ratelimit.Rule{Bucket: bucket, Limit: limit, Window: window}, "user:"+uid.Hex(), time.Now()).Allowed {
		return httpx.Err(http.StatusTooManyRequests, "rate_limited", "Too many requests, try again shortly")
	}
	return nil
}

// HandleCreate: POST /api/orders (Idempotency-Key header).
func HandleCreate(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	if err := userLimit(r.Context(), s, "order_create_user", 20, 10*time.Minute, p.UserID); err != nil {
		return err
	}
	// The bot check comes after sign-in: a 401 retried after refresh must not spend the token.
	// An idempotent replay of an existing order skips it (the client resends the same key).
	if r.Header.Get("Idempotency-Key") == "" || !s.hasIdempotent(r.Context(), p.UserID, r.Header.Get("Idempotency-Key")) {
		cfg, err := config.LoadCore()
		if err != nil {
			return err
		}
		if e := httpx.CheckHuman(r, cfg); e != nil {
			return e
		}
	}
	var in CreateInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	o, err := s.Create(r.Context(), p.UserID, r.Header.Get("Idempotency-Key"), in)
	if err != nil {
		return MapError(err)
	}
	v, err := s.view(r.Context(), o)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"order": v})
	return nil
}

// HandleList: GET /api/orders (the caller's orders).
func HandleList(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	os, err := s.ListMine(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	ids := []bson.ObjectID{}
	for _, o := range os {
		ids = append(ids, o.EventID)
	}
	evs := map[bson.ObjectID]events.Event{}
	if cur, err := s.events().Find(r.Context(), bson.M{"_id": bson.M{"$in": ids}}, options.Find().SetProjection(bson.M{"descriptionMd": 0})); err == nil {
		var list []events.Event
		_ = cur.All(r.Context(), &list)
		for _, e := range list {
			evs[e.ID] = e
		}
	}
	out := []ListItem{}
	for _, o := range os {
		e := evs[o.EventID]
		out = append(out, ListItem{OrderNo: o.OrderNo, Status: o.Status, Quantity: o.Quantity, AmountPaise: o.AmountPaise,
			NeedsRefund: o.NeedsRefund, CreatedAt: o.CreatedAt, EventTitle: e.Title, EventSlug: e.Slug, StartsAt: e.StartsAt, Timezone: e.Timezone})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"orders": out})
	return nil
}

// orderAction loads the caller's order and, for unsettled orders, asks Cashfree (throttled to
// once per 10 s per order; skipped during maintenance, which is read-only).
func orderAction(w http.ResponseWriter, r *http.Request, check bool) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	if err := userLimit(r.Context(), s, "order_read_user", 120, time.Minute, p.UserID); err != nil {
		return err
	}
	o, err := s.Owned(r.Context(), p.UserID, r.PathValue("orderNo"))
	if err != nil {
		return MapError(err)
	}
	maint := maintenance.Current(r.Context()).Enabled
	if check && !maint && (o.Status == StatusCreated || o.Status == StatusPending) {
		if o2, err := s.Reconcile(r.Context(), o); err == nil {
			o = o2
		} else {
			logx.L(r.Context()).Warn("order check failed", "orderNo", o.OrderNo, "err", err)
		}
	}
	v, err := s.view(r.Context(), o)
	if err != nil {
		return err
	}
	v.Maintenance = maint
	httpx.JSON(w, http.StatusOK, map[string]any{"order": v})
	return nil
}

// HandleGet: GET /api/orders/[orderNo]
func HandleGet(w http.ResponseWriter, r *http.Request) error { return orderAction(w, r, true) }

// HandleVerify: POST /api/orders/[orderNo]/verify
func HandleVerify(w http.ResponseWriter, r *http.Request) error { return orderAction(w, r, true) }

// HandleCancel: POST /api/orders/[orderNo]/cancel
func HandleCancel(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	o, err := s.Cancel(r.Context(), p.UserID, r.PathValue("orderNo"))
	if err != nil {
		return MapError(err)
	}
	v, err := s.view(r.Context(), o)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"order": v})
	return nil
}

// HandleMockPay: POST /api/payments/mock/[orderNo] {outcome} — mock mode only (404 otherwise).
func HandleMockPay(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	if s.CF.Mode() != "mock" {
		return httpx.ErrNotFound
	}
	var in struct {
		Outcome string `json:"outcome"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	o, err := s.Simulate(r.Context(), p.UserID, r.PathValue("orderNo"), in.Outcome)
	if err != nil {
		return MapError(err)
	}
	v, err := s.view(r.Context(), o)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"order": v})
	return nil
}

// HandleWebhook: POST /api/payments/cashfree/webhook. The raw body is verified before parsing.
func HandleWebhook(w http.ResponseWriter, r *http.Request) error {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return httpx.ErrPayloadTooBig
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	res := s.HandleWebhook(r.Context(), raw, r.Header, clientIP(r))
	httpx.JSON(w, res.Status, map[string]any{"ok": res.Status == http.StatusOK, "reason": res.Reason})
	return nil
}

// ---------------------------------------------------------------------------------------------
// Management: orders of an event
// ---------------------------------------------------------------------------------------------

// ManageItem is an order row for the event's team.
type ManageItem struct {
	OrderNo      string     `json:"orderNo"`
	Status       string     `json:"status"`
	BuyerName    string     `json:"buyerName"`
	BuyerEmail   string     `json:"buyerEmail"`
	Quantity     int        `json:"quantity"`
	AmountPaise  int64      `json:"amountPaise"`
	Source       string     `json:"source"`
	NeedsRefund  bool       `json:"needsRefund"`
	RefundReason string     `json:"refundReason,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	PaidAt       *time.Time `json:"paidAt,omitempty"`
	Invoice      *DocRef    `json:"invoice,omitempty"`
}

// HandleEventOrders: GET /api/manage/events/[id]/orders?status= (any team member).
func HandleEventOrders(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	es, err := events.Shared()
	if err != nil {
		return auth.ErrServiceMisconfigure
	}
	id, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	a := events.Actor{UserID: p.UserID, SuperAdmin: p.State.SuperAdmin}
	if _, _, err := es.Get(r.Context(), a, id); err != nil {
		return events.MapError(err)
	}
	d, err := db.DB()
	if err != nil {
		return err
	}
	f := bson.M{"eventId": id}
	switch st := r.URL.Query().Get("status"); st {
	case "":
	case "refund":
		f["needsRefund"] = true
	default:
		f["status"] = st
	}
	cur, err := d.Collection(db.CollOrders).Find(r.Context(), f, options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}).SetLimit(500))
	if err != nil {
		return err
	}
	var os []Order
	if err := cur.All(r.Context(), &os); err != nil {
		return err
	}
	invs := map[bson.ObjectID]*DocRef{}
	ids := make([]bson.ObjectID, 0, len(os))
	for _, o := range os {
		ids = append(ids, o.ID)
	}
	if cur, err := d.Collection(db.CollInvoices).Find(r.Context(), bson.M{"orderId": bson.M{"$in": ids}, "status": bson.M{"$ne": "void"}},
		options.Find().SetProjection(bson.M{"orderId": 1, "status": 1, "invoiceNo": 1})); err == nil {
		var list []struct {
			OrderID   bson.ObjectID `bson:"orderId"`
			Status    string        `bson:"status"`
			InvoiceNo string        `bson:"invoiceNo"`
		}
		_ = cur.All(r.Context(), &list)
		for _, i := range list {
			invs[i.OrderID] = &DocRef{Status: i.Status, Number: i.InvoiceNo}
		}
	}
	out := []ManageItem{}
	for _, o := range os {
		it := ManageItem{OrderNo: o.OrderNo, Status: o.Status, BuyerName: o.Buyer.Name, BuyerEmail: o.Buyer.Email, Quantity: o.Quantity,
			AmountPaise: o.AmountPaise, Source: o.Source, NeedsRefund: o.NeedsRefund, CreatedAt: o.CreatedAt, PaidAt: o.PaidAt,
			Invoice: invs[o.ID]}
		if o.RefundReason != nil {
			it.RefundReason = *o.RefundReason
		}
		out = append(out, it)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"orders": out})
	return nil
}

// HandleManualIssue: POST /api/manage/events/[id]/orders/manual (event admins; optional
// Idempotency-Key header).
func HandleManualIssue(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	es, err := events.Shared()
	if err != nil {
		return auth.ErrServiceMisconfigure
	}
	id, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	if err := userLimit(r.Context(), s, "manual_issue_user", 60, 10*time.Minute, p.UserID); err != nil {
		return err
	}
	var in ManualInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	a := events.Actor{UserID: p.UserID, SuperAdmin: p.State.SuperAdmin, IP: clientIP(r)}
	o, err := s.IssueManual(r.Context(), es, a, id, r.Header.Get("Idempotency-Key"), in)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"order": map[string]any{"orderNo": o.OrderNo, "status": o.Status,
		"quantity": o.Quantity, "amountPaise": o.AmountPaise}})
	return nil
}

// hasIdempotent reports whether the user already has an order for this Idempotency-Key.
func (s *Service) hasIdempotent(ctx context.Context, uid bson.ObjectID, key string) bool {
	n, err := s.D.Collection(db.CollOrders).CountDocuments(ctx, bson.M{"userId": uid, "idempotencyKey": key}, options.Count().SetLimit(1))
	return err == nil && n > 0
}
