package tickets

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/audit"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/orders"
	"gonext/internal/outbox"
)

// Ticket statuses.
const (
	StatusValid     = "valid"
	StatusCheckedIn = "checked_in"
	StatusCancelled = "cancelled"
)

// Check-in outcomes. Every scan gets one, so the scanner can say exactly what happened.
const (
	ResultCheckedIn        = "checked_in"         // recorded now
	ResultAlreadyCheckedIn = "already_checked_in" // an earlier scan recorded it
	ResultCancelled        = "cancelled"          // the ticket was voided
	ResultWrongEvent       = "wrong_event"        // a genuine ticket for another event
	ResultInvalid          = "invalid"            // unreadable, forged or unknown
)

var (
	ErrNotFound       = errors.New("not found")
	ErrEventNotActive = errors.New("check-in is only open for published events")
	ErrNotCheckedIn   = errors.New("this ticket is not checked in")
	ErrNoEntry        = errors.New("this ticket cannot be used for entry")
)

// Service implements ticket access and check-in.
type Service struct {
	Client *mongo.Client
	D      *mongo.Database
	Keys   []config.SigningKey
	Events *events.Service
	Now    func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Default builds a Service from the environment.
func Default() (*Service, error) {
	cfg, err := config.LoadTickets()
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
	return &Service{Client: c, D: d, Keys: cfg.QRKeys, Events: es}, nil
}

func (s *Service) tickets() *mongo.Collection { return s.D.Collection(db.CollTickets) }

// ---------------------------------------------------------------------------------------------
// Holder views
// ---------------------------------------------------------------------------------------------

// EventRef is the event as shown on a ticket.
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

// View is a ticket as its holder sees it.
type View struct {
	TicketNo     string     `json:"ticketNo"`
	OrderNo      string     `json:"orderNo"`
	AttendeeName string     `json:"attendeeName"`
	Status       string     `json:"status"`
	CheckedInAt  *time.Time `json:"checkedInAt,omitempty"`
	// Usable is true when the ticket can get its holder in: valid or checked in, for a live
	// event. Only then are the QR code, PDF and online link available.
	Usable bool      `json:"usable"`
	Past   bool      `json:"past"` // the event has ended (or is gone)
	Event  *EventRef `json:"event"`
}

func usable(t *orders.Ticket, e *events.Event) bool {
	return (t.Status == StatusValid || t.Status == StatusCheckedIn) && e != nil && !e.Deleted() && e.Status == events.StatusPublished
}

func view(t *orders.Ticket, e *events.Event, withLink bool) View {
	v := View{TicketNo: t.TicketNo, OrderNo: t.OrderNo, AttendeeName: t.AttendeeName, Status: t.Status, CheckedInAt: t.CheckedInAt, Usable: usable(t, e)}
	if e != nil {
		v.Event = &EventRef{ID: e.ID.Hex(), Slug: e.Slug, Title: e.Title, StartsAt: e.StartsAt, EndsAt: e.EndsAt, Timezone: e.Timezone,
			Venue: e.Venue, Status: e.Status, Removed: e.Deleted()}
		if withLink && v.Usable && e.OnlineURL != nil {
			v.Event.OnlineURL = *e.OnlineURL
		}
	}
	return v
}

func (s *Service) eventsByID(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]*events.Event, error) {
	out := map[bson.ObjectID]*events.Event{}
	if len(ids) == 0 {
		return out, nil
	}
	cur, err := s.D.Collection(db.CollEvents).Find(ctx, bson.M{"_id": bson.M{"$in": ids}}, options.Find().SetProjection(bson.M{"descriptionMd": 0}))
	if err != nil {
		return nil, err
	}
	var list []events.Event
	if err := cur.All(ctx, &list); err != nil {
		return nil, err
	}
	for i := range list {
		out[list[i].ID] = &list[i]
	}
	return out, nil
}

// Mine lists the caller's tickets: upcoming events first (soonest first), then past ones
// (most recent first).
func (s *Service) Mine(ctx context.Context, uid bson.ObjectID) ([]View, error) {
	cur, err := s.tickets().Find(ctx, bson.M{"userId": uid}, options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}).SetLimit(500))
	if err != nil {
		return nil, err
	}
	var ts []orders.Ticket
	if err := cur.All(ctx, &ts); err != nil {
		return nil, err
	}
	ids := []bson.ObjectID{}
	for _, t := range ts {
		ids = append(ids, t.EventID)
	}
	evs, err := s.eventsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(ts))
	for i := range ts {
		out = append(out, view(&ts[i], evs[ts[i].EventID], false))
	}
	now := s.now()
	for i := range out {
		out[i].Past = out[i].Event == nil || out[i].Event.EndsAt.Before(now)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Event, out[j].Event
		if a == nil || b == nil {
			return b == nil && a != nil
		}
		ua, ub := !a.EndsAt.Before(now), !b.EndsAt.Before(now)
		if ua != ub {
			return ua
		}
		if ua {
			return a.StartsAt.Before(b.StartsAt)
		}
		return a.StartsAt.After(b.StartsAt)
	})
	return out, nil
}

// Owned returns one of the caller's tickets with its event. Another user's ticket, or an
// unknown number, is ErrNotFound (existence never leaks).
func (s *Service) Owned(ctx context.Context, uid bson.ObjectID, ticketNo string) (*orders.Ticket, *events.Event, error) {
	if !ticketNoRE.MatchString(ticketNo) {
		return nil, nil, ErrNotFound
	}
	var t orders.Ticket
	if err := s.tickets().FindOne(ctx, bson.M{"ticketNo": ticketNo, "userId": uid}).Decode(&t); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	var e events.Event
	if err := s.D.Collection(db.CollEvents).FindOne(ctx, bson.M{"_id": t.EventID}).Decode(&e); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return &t, nil, nil
		}
		return nil, nil, err
	}
	return &t, &e, nil
}

// Get is the holder's view of one ticket (with the online link when usable).
func (s *Service) Get(ctx context.Context, uid bson.ObjectID, ticketNo string) (*View, error) {
	t, e, err := s.Owned(ctx, uid, ticketNo)
	if err != nil {
		return nil, err
	}
	v := view(t, e, true)
	return &v, nil
}

// EntryTicket returns an owned ticket that can be used for entry, for the QR and PDF.
func (s *Service) EntryTicket(ctx context.Context, uid bson.ObjectID, ticketNo string) (*orders.Ticket, *events.Event, error) {
	t, e, err := s.Owned(ctx, uid, ticketNo)
	if err != nil {
		return nil, nil, err
	}
	if !usable(t, e) {
		return nil, nil, ErrNoEntry
	}
	return t, e, nil
}

// QRPayload is the signed payload encoded in the ticket's QR code.
func (s *Service) QRPayload(t *orders.Ticket) string { return SignQR(s.Keys, t.TicketNo, t.QRSecret) }

// ---------------------------------------------------------------------------------------------
// Check-in (any team member: admin or coordinator)
// ---------------------------------------------------------------------------------------------

// CheckinTicket is the ticket as the door team sees it.
type CheckinTicket struct {
	TicketNo      string     `json:"ticketNo"`
	OrderNo       string     `json:"orderNo"`
	AttendeeName  string     `json:"attendeeName"`
	Status        string     `json:"status"`
	CheckedInAt   *time.Time `json:"checkedInAt,omitempty"`
	CheckedInBy   string     `json:"checkedInBy,omitempty"`
	CancelledAt   *time.Time `json:"cancelledAt,omitempty"`
	CancelSource  string     `json:"cancelSource,omitempty"`
	BuyerEmail    string     `json:"buyerEmail,omitempty"`
	CheckedInByID string     `json:"-"`
}

// Counts are the event's ticket totals.
type Counts struct {
	Valid     int64 `json:"valid"`
	CheckedIn int64 `json:"checkedIn"`
	Cancelled int64 `json:"cancelled"`
}

// CheckinResult is the outcome of one scan.
type CheckinResult struct {
	Result string         `json:"result"`
	Ticket *CheckinTicket `json:"ticket,omitempty"`
	Counts Counts         `json:"counts"`
}

// teamEvent authorizes a team member (404 for anyone else) and loads the event.
func (s *Service) teamEvent(ctx context.Context, a events.Actor, eventID bson.ObjectID) (*events.Event, error) {
	e, _, err := s.Events.Get(ctx, a, eventID)
	return e, err
}

func activeForCheckin(e *events.Event) error {
	if e.Deleted() || e.Status != events.StatusPublished {
		return ErrEventNotActive
	}
	return nil
}

// CheckIn records entry for a scanned QR payload or a typed ticket number. The transition
// valid → checked_in is a single conditional update, so two scanners scanning the same ticket
// at once record it exactly once; the other gets already_checked_in.
func (s *Service) CheckIn(ctx context.Context, a events.Actor, eventID bson.ObjectID, raw string) (*CheckinResult, error) {
	e, err := s.teamEvent(ctx, a, eventID)
	if err != nil {
		return nil, err
	}
	if err := activeForCheckin(e); err != nil {
		return nil, err
	}
	res := &CheckinResult{Result: ResultInvalid}
	scan, ok := ParseScan(raw)
	var t orders.Ticket
	if ok {
		err := s.tickets().FindOne(ctx, bson.M{"ticketNo": scan.TicketNo}).Decode(&t)
		switch {
		case errors.Is(err, mongo.ErrNoDocuments):
			ok = false
		case err != nil:
			return nil, err
		case !scan.Manual && !scan.Valid(s.Keys, t.QRSecret):
			ok = false
		case t.EventID != eventID:
			// A typed number for another event is treated as unknown; a genuine QR code for
			// another event is worth telling the door team about.
			if !scan.Manual {
				res.Result = ResultWrongEvent
			}
			ok = false
		}
	}
	if ok {
		if err := s.checkIn(ctx, a, &t, scan.Manual, res); err != nil {
			return nil, err
		}
	}
	if res.Counts, err = s.counts(ctx, eventID); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) checkIn(ctx context.Context, a events.Actor, t *orders.Ticket, manual bool, res *CheckinResult) error {
	now := s.now()
	var updated bool
	err := db.WithTx(ctx, s.Client, func(tx context.Context) error {
		r, err := s.tickets().UpdateOne(tx, bson.M{"_id": t.ID, "status": StatusValid},
			bson.M{"$set": bson.M{"status": StatusCheckedIn, "checkedInAt": now, "checkedInBy": a.UserID}})
		if err != nil {
			return err
		}
		updated = r.ModifiedCount == 1
		if !updated {
			return nil
		}
		return audit.Write(tx, s.D, audit.Entry{ActorID: a.UserID, Action: "ticket_checkin", TargetType: "ticket", TargetID: t.ID,
			Details: bson.M{"eventId": t.EventID, "manual": manual}, IP: a.IP})
	})
	if err != nil {
		return err
	}
	var after orders.Ticket
	if err := s.tickets().FindOne(ctx, bson.M{"_id": t.ID}).Decode(&after); err != nil {
		return err
	}
	*t = after
	switch {
	case updated:
		res.Result = ResultCheckedIn
	case t.Status == StatusCheckedIn:
		res.Result = ResultAlreadyCheckedIn
	default:
		res.Result = ResultCancelled
	}
	ct, err := s.checkinTickets(ctx, []orders.Ticket{*t}, false)
	if err != nil {
		return err
	}
	res.Ticket = &ct[0]
	return nil
}

// Undo reverts a check-in (a mistaken scan). Audited.
func (s *Service) Undo(ctx context.Context, a events.Actor, eventID bson.ObjectID, ticketNo string) (*CheckinResult, error) {
	e, err := s.teamEvent(ctx, a, eventID)
	if err != nil {
		return nil, err
	}
	if err := activeForCheckin(e); err != nil {
		return nil, err
	}
	ticketNo = strings.ToUpper(strings.TrimSpace(ticketNo))
	if !ticketNoRE.MatchString(ticketNo) {
		return nil, ErrNotFound
	}
	var t orders.Ticket
	if err := s.tickets().FindOne(ctx, bson.M{"ticketNo": ticketNo, "eventId": eventID}).Decode(&t); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		r, err := s.tickets().UpdateOne(tx, bson.M{"_id": t.ID, "status": StatusCheckedIn},
			bson.M{"$set": bson.M{"status": StatusValid}, "$unset": bson.M{"checkedInAt": "", "checkedInBy": ""}})
		if err != nil {
			return err
		}
		if r.ModifiedCount == 0 {
			return ErrNotCheckedIn
		}
		return audit.Write(tx, s.D, audit.Entry{ActorID: a.UserID, Action: "ticket_checkin_undo", TargetType: "ticket", TargetID: t.ID,
			Details: bson.M{"eventId": t.EventID}, IP: a.IP})
	})
	if err != nil {
		return nil, err
	}
	// Decode into a fresh value: Decode leaves fields the document no longer has untouched.
	var after orders.Ticket
	if err := s.tickets().FindOne(ctx, bson.M{"_id": t.ID}).Decode(&after); err != nil {
		return nil, err
	}
	ct, err := s.checkinTickets(ctx, []orders.Ticket{after}, false)
	if err != nil {
		return nil, err
	}
	res := &CheckinResult{Result: "undone", Ticket: &ct[0]}
	if res.Counts, err = s.counts(ctx, eventID); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) counts(ctx context.Context, eventID bson.ObjectID) (Counts, error) {
	var c Counts
	cur, err := s.tickets().Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"eventId": eventID}}},
		{{Key: "$group", Value: bson.M{"_id": "$status", "n": bson.M{"$sum": 1}}}},
	})
	if err != nil {
		return c, err
	}
	var rows []struct {
		ID string `bson:"_id"`
		N  int64  `bson:"n"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return c, err
	}
	for _, r := range rows {
		switch r.ID {
		case StatusValid:
			c.Valid = r.N
		case StatusCheckedIn:
			c.CheckedIn = r.N
		case StatusCancelled:
			c.Cancelled = r.N
		}
	}
	return c, nil
}

// checkinTickets builds team views, resolving who checked each ticket in and, optionally,
// the buyer's email.
func (s *Service) checkinTickets(ctx context.Context, ts []orders.Ticket, withBuyer bool) ([]CheckinTicket, error) {
	userIDs := []bson.ObjectID{}
	orderIDs := []bson.ObjectID{}
	for _, t := range ts {
		if t.CheckedInBy != nil {
			userIDs = append(userIDs, *t.CheckedInBy)
		}
		orderIDs = append(orderIDs, t.OrderID)
	}
	names := map[bson.ObjectID]string{}
	if len(userIDs) > 0 {
		cur, err := s.D.Collection(db.CollUsers).Find(ctx, bson.M{"_id": bson.M{"$in": userIDs}}, options.Find().SetProjection(bson.M{"name": 1}))
		if err != nil {
			return nil, err
		}
		var us []struct {
			ID   bson.ObjectID `bson:"_id"`
			Name string        `bson:"name"`
		}
		if err := cur.All(ctx, &us); err != nil {
			return nil, err
		}
		for _, u := range us {
			names[u.ID] = u.Name
		}
	}
	emails := map[bson.ObjectID]string{}
	if withBuyer && len(orderIDs) > 0 {
		cur, err := s.D.Collection(db.CollOrders).Find(ctx, bson.M{"_id": bson.M{"$in": orderIDs}}, options.Find().SetProjection(bson.M{"buyer.email": 1}))
		if err != nil {
			return nil, err
		}
		var os []struct {
			ID    bson.ObjectID `bson:"_id"`
			Buyer struct {
				Email string `bson:"email"`
			} `bson:"buyer"`
		}
		if err := cur.All(ctx, &os); err != nil {
			return nil, err
		}
		for _, o := range os {
			emails[o.ID] = o.Buyer.Email
		}
	}
	out := make([]CheckinTicket, 0, len(ts))
	for _, t := range ts {
		ct := CheckinTicket{TicketNo: t.TicketNo, OrderNo: t.OrderNo, AttendeeName: t.AttendeeName, Status: t.Status,
			CheckedInAt: t.CheckedInAt, CancelledAt: t.CancelledAt, BuyerEmail: emails[t.OrderID]}
		if t.CheckedInBy != nil {
			ct.CheckedInBy = names[*t.CheckedInBy]
		}
		if t.CancelSource != nil {
			ct.CancelSource = *t.CancelSource
		}
		out = append(out, ct)
	}
	return out, nil
}

// AttendeeList is the event's tickets for the team.
type AttendeeList struct {
	Tickets   []CheckinTicket `json:"tickets"`
	Counts    Counts          `json:"counts"`
	Truncated bool            `json:"truncated"`
}

const attendeeLimit = 2000

// Counts returns the event's ticket totals (any team member).
func (s *Service) Counts(ctx context.Context, a events.Actor, eventID bson.ObjectID) (Counts, error) {
	if _, err := s.teamEvent(ctx, a, eventID); err != nil {
		return Counts{}, err
	}
	return s.counts(ctx, eventID)
}

// Attendees lists the event's tickets, filtered by status and a search over attendee names
// and ticket numbers.
func (s *Service) Attendees(ctx context.Context, a events.Actor, eventID bson.ObjectID, q, status string) (*AttendeeList, error) {
	if _, err := s.teamEvent(ctx, a, eventID); err != nil {
		return nil, err
	}
	f := bson.M{"eventId": eventID}
	switch status {
	case StatusValid, StatusCheckedIn, StatusCancelled:
		f["status"] = status
	}
	if q = strings.TrimSpace(q); q != "" {
		if len(q) > 100 {
			q = q[:100]
		}
		f["$or"] = bson.A{
			bson.M{"attendeeName": bson.M{"$regex": regexp.QuoteMeta(q), "$options": "i"}},
			bson.M{"ticketNo": bson.M{"$regex": "^" + regexp.QuoteMeta(strings.ToUpper(q))}},
			bson.M{"orderNo": strings.ToUpper(q)},
		}
	}
	cur, err := s.tickets().Find(ctx, f, options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}, {Key: "seq", Value: 1}}).SetLimit(attendeeLimit+1))
	if err != nil {
		return nil, err
	}
	var ts []orders.Ticket
	if err := cur.All(ctx, &ts); err != nil {
		return nil, err
	}
	out := &AttendeeList{}
	if len(ts) > attendeeLimit {
		ts, out.Truncated = ts[:attendeeLimit], true
	}
	if out.Tickets, err = s.checkinTickets(ctx, ts, true); err != nil {
		return nil, err
	}
	if out.Counts, err = s.counts(ctx, eventID); err != nil {
		return nil, err
	}
	return out, nil
}

// ---------------------------------------------------------------------------------------------
// Admin void
// ---------------------------------------------------------------------------------------------

var (
	ErrAdminsOnly       = errors.New("only event admins can do this")
	ErrAlreadyCancelled = errors.New("this ticket is already cancelled")
	ErrReasonRequired   = errors.New("give a reason (up to 300 characters)")
)

// Void cancels one ticket (cancelSource admin_void) and frees its seat, in one transaction.
// On a paid order the ticket's price is flagged for refund (needsRefund, refundReason
// ticket_voided, refundPaise += unit price). The buyer is emailed. Event admins only, on
// published events; audited.
func (s *Service) Void(ctx context.Context, a events.Actor, eventID bson.ObjectID, ticketNo, reason string) (*CheckinTicket, error) {
	e, role, err := s.Events.Get(ctx, a, eventID)
	if err != nil {
		return nil, err
	}
	if role != events.RoleAdmin && role != events.RoleSuperAdmin {
		return nil, ErrAdminsOnly
	}
	if err := activeForCheckin(e); err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len([]rune(reason)) > 300 {
		return nil, ErrReasonRequired
	}
	ticketNo = strings.ToUpper(strings.TrimSpace(ticketNo))
	if !ticketNoRE.MatchString(ticketNo) {
		return nil, ErrNotFound
	}
	now := s.now()
	var t orders.Ticket
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		err := s.tickets().FindOneAndUpdate(tx,
			bson.M{"ticketNo": ticketNo, "eventId": eventID, "status": bson.M{"$in": bson.A{StatusValid, StatusCheckedIn}}},
			bson.M{"$set": bson.M{"status": StatusCancelled, "cancelSource": "admin_void", "cancelledAt": now, "voidReason": reason}},
			options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&t)
		if errors.Is(err, mongo.ErrNoDocuments) {
			n, err := s.tickets().CountDocuments(tx, bson.M{"ticketNo": ticketNo, "eventId": eventID})
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrNotFound
			}
			return ErrAlreadyCancelled
		}
		if err != nil {
			return err
		}
		var o orders.Order
		if err := s.D.Collection(db.CollOrders).FindOne(tx, bson.M{"_id": t.OrderID}).Decode(&o); err != nil {
			return err
		}
		refund := o.Status == orders.StatusPaid && o.UnitPricePaise > 0
		if refund {
			set := bson.M{"needsRefund": true, "updatedAt": now}
			if o.RefundReason == nil {
				set["refundReason"] = orders.RefundTicketVoided
			}
			if _, err := s.D.Collection(db.CollOrders).UpdateOne(tx, bson.M{"_id": o.ID},
				bson.M{"$set": set, "$inc": bson.M{"refundPaise": o.UnitPricePaise}}); err != nil {
				return err
			}
		}
		if _, err := outbox.Enqueue(tx, s.D, outbox.Msg{
			Kind: "ticket_voided", To: o.Buyer.Email, DedupeKey: "ticket_voided:" + t.ID.Hex(),
			Payload: bson.M{"Name": o.Buyer.Name, "Title": e.Title, "Attendee": t.AttendeeName, "TicketNo": t.TicketNo,
				"Refund": refund, "path": "/orders/" + o.OrderNo},
		}); err != nil {
			return err
		}
		if err := audit.Write(tx, s.D, audit.Entry{ActorID: a.UserID, Action: "ticket_voided", TargetType: "ticket", TargetID: t.ID,
			Details: bson.M{"eventId": eventID, "orderId": o.ID, "refund": refund}, IP: a.IP}); err != nil {
			return err
		}
		// Last write: the hot event document. An admin void frees the seat (plan R4 §2.6).
		_, err = s.D.Collection(db.CollEvents).UpdateOne(tx, bson.M{"_id": eventID}, bson.M{"$inc": bson.M{"soldCount": -1}})
		return err
	})
	if err != nil {
		return nil, err
	}
	ct, err := s.checkinTickets(ctx, []orders.Ticket{t}, true)
	if err != nil {
		return nil, err
	}
	return &ct[0], nil
}

// MaxPrint is the most tickets one printable PDF holds.
const MaxPrint = 200

// Printable returns tickets for the team to print, admins only: the given numbers, or else
// every valid ticket of the event (at most MaxPrint). Audited.
func (s *Service) Printable(ctx context.Context, a events.Actor, eventID bson.ObjectID, ticketNos []string) ([]orders.Ticket, *events.Event, error) {
	e, role, err := s.Events.Get(ctx, a, eventID)
	if err != nil {
		return nil, nil, err
	}
	if role != events.RoleAdmin && role != events.RoleSuperAdmin {
		return nil, nil, ErrAdminsOnly
	}
	if err := activeForCheckin(e); err != nil {
		return nil, nil, err
	}
	f := bson.M{"eventId": eventID, "status": StatusValid}
	if len(ticketNos) > 0 {
		if len(ticketNos) > MaxPrint {
			ticketNos = ticketNos[:MaxPrint]
		}
		f["ticketNo"] = bson.M{"$in": ticketNos}
	}
	cur, err := s.tickets().Find(ctx, f, options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}, {Key: "seq", Value: 1}}).SetLimit(MaxPrint))
	if err != nil {
		return nil, nil, err
	}
	var ts []orders.Ticket
	if err := cur.All(ctx, &ts); err != nil {
		return nil, nil, err
	}
	if len(ts) == 0 {
		return nil, nil, ErrNotFound
	}
	if err := audit.Write(ctx, s.D, audit.Entry{ActorID: a.UserID, Action: "tickets_printed", TargetType: "event", TargetID: eventID,
		Details: bson.M{"count": len(ts)}, IP: a.IP}); err != nil {
		return nil, nil, err
	}
	return ts, e, nil
}
