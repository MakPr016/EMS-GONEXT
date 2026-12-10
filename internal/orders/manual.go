package orders

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/audit"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/phone"
)

// Manual payment kinds.
const (
	ManualComplimentary = "complimentary" // no charge
	ManualOffline       = "offline"       // paid outside Cashfree (cash, bank transfer) at the event price
)

// ErrAdminsOnly: the caller is on the event's team but not an admin.
var ErrAdminsOnly = errors.New("only event admins can do this")

// ManualInput is an admin's ticket issue.
type ManualInput struct {
	Email         string   `json:"email"`
	Name          string   `json:"name"`
	Phone         string   `json:"phone"`
	Quantity      int      `json:"quantity"`
	AttendeeNames []string `json:"attendeeNames"`
	Payment       string   `json:"payment"`
	Note          string   `json:"note"`
}

const maxManualQuantity = 50

func (in *ManualInput) clean() error {
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	in.Name = strings.TrimSpace(in.Name)
	in.Note = strings.TrimSpace(in.Note)
	if a, err := mail.ParseAddress(in.Email); err != nil || a.Address != in.Email || len(in.Email) > 254 {
		return invalid("email", "Enter a valid email address")
	}
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 200 {
		return invalid("name", "Enter the buyer's name (up to 200 characters)")
	}
	if strings.TrimSpace(in.Phone) != "" {
		p, err := phone.Normalize(in.Phone)
		if err != nil {
			return invalid("phone", "Enter a valid phone number")
		}
		in.Phone = p
	}
	if in.Quantity < 1 || in.Quantity > maxManualQuantity {
		return invalid("quantity", "Issue between 1 and 50 tickets at a time")
	}
	if in.AttendeeNames == nil {
		in.AttendeeNames = []string{} // stored as an array, never null
	}
	if len(in.AttendeeNames) > in.Quantity {
		return invalid("attendeeNames", "One name per ticket")
	}
	for i, n := range in.AttendeeNames {
		in.AttendeeNames[i] = strings.TrimSpace(n)
		if utf8.RuneCountInString(in.AttendeeNames[i]) > 200 {
			return invalid("attendeeNames", "Attendee names can be at most 200 characters")
		}
	}
	if in.Payment != ManualComplimentary && in.Payment != ManualOffline {
		return invalid("payment", "Choose complimentary or paid offline")
	}
	if utf8.RuneCountInString(in.Note) > 300 {
		return invalid("note", "The note can be at most 300 characters")
	}
	return nil
}

// IssueManual lets an event admin issue tickets directly: complimentary, or paid offline at
// the event price. The buyer's account is found by email, or created as a claimable stub.
// Capacity applies as for any order; per-person limits don't. The order is written paid with
// its tickets, invoice (when it costs money, or complimentary with INVOICE_COMPLIMENTARY) and
// confirmation email in one transaction. idemKey (optional) makes a resubmission return the
// first order. Audited.
func (s *Service) IssueManual(ctx context.Context, es *events.Service, a events.Actor, eventID bson.ObjectID, idemKey string, in ManualInput) (*Order, error) {
	e, role, err := es.Get(ctx, a, eventID)
	if err != nil {
		return nil, err
	}
	if role != events.RoleAdmin && role != events.RoleSuperAdmin {
		return nil, ErrAdminsOnly
	}
	if err := in.clean(); err != nil {
		return nil, err
	}
	if e.Deleted() || e.Status != events.StatusPublished {
		return nil, ErrRegistrationClosed
	}
	uid, _, err := s.userByEmail(ctx, in.Email, in.Name, in.Phone)
	if err != nil {
		return nil, err
	}
	var key *string
	if k := strings.TrimSpace(idemKey); k != "" {
		if len(k) > 80 {
			return nil, invalid("idempotencyKey", "Idempotency-Key is too long")
		}
		k = "admin:" + k
		key = &k
		var prior Order
		if err := s.orders().FindOne(ctx, bson.M{"userId": uid, "idempotencyKey": k}).Decode(&prior); err == nil {
			return &prior, nil
		}
	}
	unit := int64(0)
	if in.Payment == ManualOffline {
		unit = e.PricePaise
	}
	now := s.now()
	o := &Order{
		ID: bson.NewObjectID(), OrderNo: NewOrderNo(now), UserID: uid, EventID: eventID, Quantity: in.Quantity,
		UnitPricePaise: unit, AmountPaise: unit * int64(in.Quantity), Currency: "INR", Status: StatusPaid, Source: SourceAdmin,
		IdempotencyKey: key, AttendeeNames: in.AttendeeNames, Buyer: Buyer{Name: in.Name, Email: in.Email, Phone: in.Phone},
		StatusHistory: []HistoryEntry{{Status: StatusPaid, At: now, Reason: "issued_by_admin:" + in.Payment}},
		PaidAt:        &now, CreatedAt: now, UpdatedAt: now,
	}
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		doc, err := bson.Marshal(o)
		if err != nil {
			return err
		}
		var m bson.M
		if err := bson.Unmarshal(doc, &m); err != nil {
			return err
		}
		m["manual"] = bson.M{"payment": in.Payment, "note": in.Note, "issuedBy": a.UserID}
		if _, err := s.orders().InsertOne(tx, m); err != nil {
			return err
		}
		if _, err := s.issue(tx, o, now); err != nil {
			return err
		}
		if err := audit.Write(tx, s.D, audit.Entry{ActorID: a.UserID, Action: "tickets_issued_manually", TargetType: "order", TargetID: o.ID,
			Details: bson.M{"eventId": eventID, "quantity": in.Quantity, "payment": in.Payment}, IP: a.IP}); err != nil {
			return err
		}
		// Last write: the hot event document (seats).
		r, err := s.events().UpdateOne(tx, bson.M{
			"_id": eventID, "status": events.StatusPublished, "deletedAt": nil,
			"$expr": bson.M{"$lte": bson.A{bson.M{"$add": bson.A{"$soldCount", "$reservedCount", in.Quantity}}, "$capacity"}},
		}, bson.M{"$inc": bson.M{"soldCount": in.Quantity}})
		if err != nil {
			return err
		}
		if r.MatchedCount == 0 {
			return ErrSoldOut
		}
		return nil
	})
	if err != nil {
		if key != nil && db.IsDuplicateKey(err) {
			var prior Order
			if e2 := s.orders().FindOne(ctx, bson.M{"userId": uid, "idempotencyKey": *key}).Decode(&prior); e2 == nil {
				return &prior, nil
			}
		}
		return nil, err
	}
	s.sendConfirmation(ctx, o.OrderNo)
	return o, nil
}
