package events

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/audit"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/jobs"
	"gonext/internal/logx"
	"gonext/internal/media"
)

// Errors surfaced to handlers (mapped to HTTP statuses in http.go).
var (
	ErrNotFound         = errors.New("event not found")
	ErrInsufficientRole = errors.New("insufficient role")
	ErrEventDeleted     = errors.New("this event has been deleted")
	ErrNotDeleted       = errors.New("this event is not deleted")
	ErrEventCancelled   = errors.New("this event has been cancelled and can no longer be edited")
	ErrVersionConflict  = errors.New("the event was changed by someone else; reload to see the latest version")
	ErrCannotCreate     = errors.New("you don't have permission to create events")
	ErrUploadsDisabled  = errors.New("image uploads are not configured")
)

// StateError is a refused state transition (409) with a user-facing message.
type StateError struct{ Code, Message string }

func (e *StateError) Error() string { return e.Message }

func stateErr(code, msg string) error { return &StateError{Code: code, Message: msg} }

// RoleError is a 403 for a member who lacks the capability; Field names the input that needed it.
type RoleError struct{ Field string }

func (e *RoleError) Error() string { return ErrInsufficientRole.Error() }
func (e *RoleError) Unwrap() error { return ErrInsufficientRole }
func roleErr(field string) error   { return &RoleError{Field: field} }

func isSalesField(field string) bool { return salesFields[field] }

// salesFields need the admin role; every other editable field is open to coordinators.
var salesFields = map[string]bool{
	"pricePaise": true, "capacity": true, "maxPerOrder": true, "maxPerUser": true,
	"regOpensAt": true, "regClosesAt": true, "slug": true,
}

// logisticsFields trigger a notification to ticket holders when changed on a published event.
var logisticsFields = map[string]bool{"startsAt": true, "endsAt": true, "timezone": true, "venue": true, "onlineUrl": true}

// Service implements event management.
type Service struct {
	Client     *mongo.Client
	D          *mongo.Database
	Now        func() time.Time
	MediaCfg   *config.Media // nil: images are served by /api/media
	Store      media.Store   // nil: uploads disabled
	Revalidate func(ctx context.Context, tags ...string)
}

// Default builds the Service from configuration and the shared client. Media is optional: when
// its configuration is missing, uploads return 503 and everything else works.
func Default() (*Service, error) {
	c, err := db.Client()
	if err != nil {
		return nil, err
	}
	d, err := db.DB()
	if err != nil {
		return nil, err
	}
	core, err := config.LoadCore()
	if err != nil {
		return nil, err
	}
	s := &Service{Client: c, D: d, Revalidate: HTTPRevalidator(core.RevalidateURL, core.RevalidateSecret)}
	if st, mcfg, err := media.Shared(); err == nil {
		s.Store, s.MediaCfg = st, mcfg
	} else {
		logx.L(context.Background()).Warn("media uploads disabled", "err", err)
	}
	return s, nil
}

func (s *Service) coll() *mongo.Collection { return s.D.Collection(db.CollEvents) }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) revalidate(ctx context.Context, e *Event) {
	forgetSlug(e.Slug)
	if s.Revalidate == nil || !e.EverPublished {
		return
	}
	s.Revalidate(ctx, "events", "event:"+e.Slug)
}

// Actor is the caller of a management operation.
type Actor struct {
	UserID     bson.ObjectID
	SuperAdmin bool
	IP         string
}

// need is the capability an operation requires.
type need int

const (
	needView need = iota
	needEditDetails
	needAdmin
	needRestore
)

func (s *Service) load(ctx context.Context, id bson.ObjectID) (*Event, error) {
	var e Event
	err := s.coll().FindOne(ctx, bson.M{"_id": id}).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// RoleOf returns the caller's role on an event ("" when none). Read on every call, so removing
// a member takes effect immediately.
func (s *Service) RoleOf(ctx context.Context, a Actor, eventID bson.ObjectID) (string, error) {
	if a.SuperAdmin {
		return RoleSuperAdmin, nil
	}
	var m Member
	err := s.D.Collection(db.CollEventMembers).FindOne(ctx, bson.M{"eventId": eventID, "userId": a.UserID}).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return m.Role, nil
}

// authorize loads the event and checks the caller's capability. Non-members get ErrNotFound
// (existence never leaks); members lacking the capability get ErrInsufficientRole.
func (s *Service) authorize(ctx context.Context, a Actor, id bson.ObjectID, n need) (*Event, string, error) {
	e, err := s.load(ctx, id)
	if err != nil {
		return nil, "", err
	}
	role, err := s.RoleOf(ctx, a, id)
	if err != nil {
		return nil, "", err
	}
	if role == "" {
		return nil, "", ErrNotFound
	}
	admin := role == RoleAdmin || role == RoleSuperAdmin
	if e.Deleted() {
		switch n {
		case needView:
			if !admin {
				return nil, "", ErrNotFound // coordinators lose access to deleted events
			}
		case needRestore:
			if role != RoleSuperAdmin {
				return nil, "", ErrInsufficientRole
			}
		default:
			if !admin {
				return nil, "", ErrNotFound
			}
			return nil, "", ErrEventDeleted
		}
		return e, role, nil
	}
	switch n {
	case needAdmin:
		if !admin {
			return nil, "", ErrInsufficientRole
		}
	case needRestore:
		if role != RoleSuperAdmin {
			return nil, "", ErrInsufficientRole
		}
		return nil, "", ErrNotDeleted
	}
	return e, role, nil
}

// ---------------------------------------------------------------------------------------------
// The single write path
// ---------------------------------------------------------------------------------------------

// commit writes next over cur (which must have been read in tx), bumping the version, and
// appends the revision and audit rows in the same transaction.
func (s *Service) commit(tx context.Context, a Actor, cur, next *Event, action string, reason *string, extra []Change) error {
	now := s.now()
	next.Version = cur.Version + 1
	next.UpdatedAt = now
	next.UpdatedBy = a.UserID
	set := bson.M{
		"slug": next.Slug, "title": next.Title, "summary": next.Summary, "descriptionMd": next.DescriptionMd,
		"cover": next.Cover, "venue": next.Venue, "onlineUrl": next.OnlineURL, "status": next.Status,
		"everPublished": next.EverPublished, "startsAt": next.StartsAt, "endsAt": next.EndsAt, "timezone": next.Timezone,
		"pricePaise": next.PricePaise, "capacity": next.Capacity, "maxPerOrder": next.MaxPerOrder, "maxPerUser": next.MaxPerUser,
		"regOpensAt": next.RegOpensAt, "regClosesAt": next.RegClosesAt, "version": next.Version,
		"updatedBy": next.UpdatedBy, "updatedAt": next.UpdatedAt, "publishedAt": next.PublishedAt,
		"cancelledAt": next.CancelledAt, "cancelReason": next.CancelReason, "deletedAt": next.DeletedAt,
		"deletedBy": next.DeletedBy, "deleteReason": next.DeleteReason,
	}
	res, err := s.coll().UpdateOne(tx, bson.M{"_id": cur.ID, "version": cur.Version}, bson.M{"$set": set})
	if err != nil {
		if db.IsDuplicateKey(err) {
			return invalid("slug", "That link is already taken")
		}
		return err
	}
	if res.MatchedCount == 0 {
		return ErrVersionConflict
	}
	changes := append(Diff(cur, next), extra...)
	return s.appendRevision(tx, a, next, action, reason, changes, now)
}

func (s *Service) appendRevision(tx context.Context, a Actor, e *Event, action string, reason *string, changes []Change, now time.Time) error {
	actor := a.UserID
	if _, err := s.D.Collection(db.CollEventRevisions).InsertOne(tx, Revision{
		EventID: e.ID, Version: e.Version, Action: action, ActorID: &actor, At: now,
		Snapshot: Snapshot(e), Changes: changes, Reason: reason, SchemaV: RevisionSchemaV,
	}); err != nil {
		return err
	}
	fields := make([]string, 0, len(changes))
	for _, c := range changes {
		fields = append(fields, c.Field)
	}
	return audit.Write(tx, s.D, audit.Entry{
		ActorID: a.UserID, Action: "event_" + action, TargetType: "event", TargetID: e.ID,
		Details: bson.M{"version": e.Version, "fields": fields}, IP: a.IP,
	})
}

// ---------------------------------------------------------------------------------------------
// Create
// ---------------------------------------------------------------------------------------------

// CanCreate reports whether the user may create events (super-admin or canCreateEvents).
func (s *Service) CanCreate(ctx context.Context, uid bson.ObjectID) (bool, error) {
	var u struct {
		IsSuperAdmin    bool `bson:"isSuperAdmin"`
		CanCreateEvents bool `bson:"canCreateEvents"`
		Disabled        bool `bson:"disabled"`
		Anonymised      any  `bson:"anonymisedAt"`
	}
	err := s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": uid}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !u.Disabled && u.Anonymised == nil && (u.IsSuperAdmin || u.CanCreateEvents), nil
}

// Create makes a draft event; the creator becomes its admin.
func (s *Service) Create(ctx context.Context, a Actor, in Input) (*Event, error) {
	ok, err := s.CanCreate(ctx, a.UserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrCannotCreate
	}
	now := s.now()
	e := &Event{
		ID: bson.NewObjectID(), Status: StatusDraft, Timezone: "Asia/Kolkata", Currency: "INR",
		Capacity: 100, MaxPerOrder: 5, MaxPerUser: 10, Version: 1,
		CreatedBy: a.UserID, UpdatedBy: a.UserID, CreatedAt: now, UpdatedAt: now,
	}
	if !in.Title.Set || !in.StartsAt.Set || !in.EndsAt.Set {
		switch {
		case !in.Title.Set:
			return nil, invalid("title", "Give the event a title")
		case !in.StartsAt.Set:
			return nil, invalid("startsAt", "Enter when the event starts")
		default:
			return nil, invalid("endsAt", "Enter when the event ends")
		}
	}
	if err := applyInput(e, e, in); err != nil {
		return nil, err
	}
	if err := checkTimes(nil, e, now); err != nil {
		return nil, err
	}
	customSlug := in.Slug.Set && !in.Slug.Null // applyInput already set e.Slug
	if !customSlug {
		e.Slug = NewSlug(e.Title)
	}
	for attempt := 0; ; attempt++ {
		err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
			if _, err := s.coll().InsertOne(tx, e); err != nil {
				return err
			}
			if _, err := s.D.Collection(db.CollEventMembers).InsertOne(tx, Member{
				ID: bson.NewObjectID(), EventID: e.ID, UserID: a.UserID, Role: RoleAdmin, AddedBy: a.UserID, AddedAt: now,
			}); err != nil {
				return err
			}
			extra := []Change{{Field: "member", To: bson.M{"userId": a.UserID.Hex(), "role": RoleAdmin}}}
			return s.appendRevision(tx, a, e, ActCreate, nil, append(Diff(nil, e), extra...), now)
		})
		if err != nil && db.IsDuplicateKey(err) {
			if customSlug {
				return nil, invalid("slug", "That link is already taken")
			}
			if attempt < 3 {
				e.Slug = NewSlug(e.Title)
				continue
			}
		}
		break
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

// ---------------------------------------------------------------------------------------------
// Read
// ---------------------------------------------------------------------------------------------

// Get returns an event for its team.
func (s *Service) Get(ctx context.Context, a Actor, id bson.ObjectID) (*Event, string, error) {
	return s.authorize(ctx, a, id, needView)
}

// ---------------------------------------------------------------------------------------------
// Update
// ---------------------------------------------------------------------------------------------

// Update applies a PATCH. Coordinators may change details; price, capacity, limits,
// registration window and slug need the admin role. in.Version must match the stored version.
func (s *Service) Update(ctx context.Context, a Actor, id bson.ObjectID, in Input) (*Event, string, error) {
	_, role, err := s.authorize(ctx, a, id, needEditDetails)
	if err != nil {
		return nil, "", err
	}
	if in.Version <= 0 {
		return nil, "", invalid("version", "version is required")
	}
	var out *Event
	var changed bool
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		changed = false
		cur, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if cur.Deleted() {
			return ErrEventDeleted
		}
		if cur.Status == StatusCancelled {
			return ErrEventCancelled
		}
		if cur.Version != in.Version {
			return ErrVersionConflict
		}
		next := *cur
		if err := applyInput(cur, &next, in); err != nil {
			return err
		}
		changes := Diff(cur, &next)
		if len(changes) == 0 {
			out = cur
			return nil
		}
		if role == RoleCoordinator {
			for _, c := range changes {
				if isSalesField(c.Field) {
					return roleErr(c.Field)
				}
			}
		}
		if next.Slug != cur.Slug && cur.EverPublished {
			return invalid("slug", "The link can't change after the event has been published")
		}
		if next.Capacity < cur.SoldCount+cur.ReservedCount {
			return invalid("capacity", "Capacity can't be below the seats already sold or held")
		}
		if err := checkTimes(cur, &next, s.now()); err != nil {
			return err
		}
		if cur.Status == StatusPublished {
			if err := checkPublishable(&next); err != nil {
				return err
			}
		}
		if err := s.commit(tx, a, cur, &next, ActUpdate, nil, nil); err != nil {
			return err
		}
		if cur.Status == StatusPublished {
			notify := false
			for _, c := range changes {
				if logisticsFields[c.Field] {
					notify = true
				}
			}
			if notify {
				n, err := s.D.Collection(db.CollTickets).CountDocuments(tx, bson.M{"eventId": id, "status": "valid"})
				if err != nil {
					return err
				}
				if n > 0 {
					if _, err := jobs.Enqueue(tx, s.D, JobNotifyChanged, bson.M{"eventId": id, "version": next.Version}, s.now()); err != nil {
						return err
					}
				}
			}
		}
		out, changed = &next, true
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if changed {
		s.revalidate(ctx, out)
	}
	return out, role, nil
}

// applyInput validates in and applies the fields it sets to next (cur is the stored state, or
// next itself when creating).
func applyInput(cur, next *Event, in Input) error {
	if in.Title.Set {
		t := cleanLine(in.Title.V)
		if err := checkLen("title", t, MaxTitle, true); err != nil {
			return err
		}
		next.Title = t
	}
	if in.Summary.Set {
		t := cleanLine(in.Summary.V)
		if err := checkLen("summary", t, MaxSummary, false); err != nil {
			return err
		}
		next.Summary = t
	}
	if in.DescriptionMd.Set {
		t := cleanText(in.DescriptionMd.V)
		if len(t) > MaxDescription {
			return invalid("descriptionMd", "The description is too long (at most 50 KB)")
		}
		next.DescriptionMd = t
	}
	if in.Venue.Set {
		if in.Venue.Null {
			next.Venue = nil
		} else {
			v := VenueInput{Name: cleanLine(in.Venue.V.Name), Address: cleanLine(in.Venue.V.Address)}
			mapURL, err := CleanURL("venue.mapUrl", in.Venue.V.MapURL)
			if err != nil {
				return err
			}
			switch {
			case v.Name == "" && v.Address == "" && mapURL == "":
				next.Venue = nil
			case v.Name == "":
				return invalid("venue.name", "Enter the venue name")
			default:
				if err := checkLen("venue.name", v.Name, 200, true); err != nil {
					return err
				}
				if err := checkLen("venue.address", v.Address, 500, false); err != nil {
					return err
				}
				next.Venue = &Venue{Name: v.Name, Address: v.Address, MapURL: mapURL}
			}
		}
	}
	if in.OnlineURL.Set {
		u := ""
		if !in.OnlineURL.Null {
			var err error
			if u, err = CleanURL("onlineUrl", in.OnlineURL.V); err != nil {
				return err
			}
		}
		if u == "" {
			next.OnlineURL = nil
		} else {
			next.OnlineURL = &u
		}
	}

	// Times: wall-clock values in the (new) timezone. If only the timezone changes, the stored
	// times keep their wall-clock reading in the new zone.
	oldLoc := cur.Location()
	loc := oldLoc
	if in.Timezone.Set {
		l, err := LoadZone("timezone", in.Timezone.V)
		if err != nil {
			return err
		}
		loc = l
		next.Timezone = l.String()
	}
	zoneChanged := loc.String() != oldLoc.String()
	rezone := func(t time.Time) time.Time {
		w := t.In(oldLoc)
		return time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), 0, 0, loc).UTC()
	}
	setTime := func(field string, o Opt[string], dst *time.Time) error {
		switch {
		case o.Set && (o.Null || strings.TrimSpace(o.V) == ""):
			return invalid(field, "Enter a date and time")
		case o.Set:
			t, err := ParseLocal(field, o.V, loc)
			if err != nil {
				return err
			}
			*dst = t
		case zoneChanged && !dst.IsZero():
			*dst = rezone(*dst)
		}
		return nil
	}
	setOptTime := func(field string, o Opt[string], dst **time.Time) error {
		switch {
		case o.Set && (o.Null || strings.TrimSpace(o.V) == ""):
			*dst = nil
		case o.Set:
			t, err := ParseLocal(field, o.V, loc)
			if err != nil {
				return err
			}
			*dst = &t
		case zoneChanged && *dst != nil:
			t := rezone(**dst)
			*dst = &t
		}
		return nil
	}
	if err := setTime("startsAt", in.StartsAt, &next.StartsAt); err != nil {
		return err
	}
	if err := setTime("endsAt", in.EndsAt, &next.EndsAt); err != nil {
		return err
	}
	if err := setOptTime("regOpensAt", in.RegOpensAt, &next.RegOpensAt); err != nil {
		return err
	}
	if err := setOptTime("regClosesAt", in.RegClosesAt, &next.RegClosesAt); err != nil {
		return err
	}

	if in.PricePaise.Set {
		p := in.PricePaise.V
		if in.PricePaise.Null || p < 0 || (p > 0 && p < MinPricePaise) || p > MaxPricePaise {
			return invalid("pricePaise", "Enter 0 for a free event, or a price from ₹1 to ₹10,00,000")
		}
		next.PricePaise = p
	}
	if in.Capacity.Set {
		if in.Capacity.Null || in.Capacity.V < 1 || in.Capacity.V > MaxCapacity {
			return invalid("capacity", "Capacity must be between 1 and 10,00,000")
		}
		next.Capacity = in.Capacity.V
	}
	if in.MaxPerOrder.Set {
		if in.MaxPerOrder.Null || in.MaxPerOrder.V < 1 || in.MaxPerOrder.V > MaxPerOrderCap {
			return invalid("maxPerOrder", "Tickets per order must be between 1 and 20")
		}
		next.MaxPerOrder = in.MaxPerOrder.V
	}
	if in.MaxPerUser.Set {
		if in.MaxPerUser.Null || in.MaxPerUser.V < 1 || in.MaxPerUser.V > MaxPerUserCap {
			return invalid("maxPerUser", "Tickets per person must be between 1 and 100")
		}
		next.MaxPerUser = in.MaxPerUser.V
	}
	if next.MaxPerOrder > next.MaxPerUser {
		return invalid("maxPerOrder", "Tickets per order can't exceed tickets per person")
	}
	if in.Slug.Set && !in.Slug.Null {
		sl := strings.ToLower(strings.TrimSpace(in.Slug.V))
		if !SlugPattern.MatchString(sl) || strings.Contains(sl, "--") {
			return invalid("slug", "Use 3–100 lowercase letters, digits and single hyphens")
		}
		next.Slug = sl
	}
	return nil
}

// checkTimes validates the schedule. cur is nil when creating.
func checkTimes(cur, next *Event, now time.Time) error {
	if !next.EndsAt.After(next.StartsAt) {
		return invalid("endsAt", "The event must end after it starts")
	}
	if next.EndsAt.Sub(next.StartsAt) > 60*24*time.Hour {
		return invalid("endsAt", "Events can last at most 60 days")
	}
	startsChanged := cur == nil || !cur.StartsAt.Equal(next.StartsAt)
	if startsChanged && next.StartsAt.Before(now.Add(-time.Minute)) {
		return invalid("startsAt", "The start time is in the past")
	}
	if next.RegOpensAt != nil && !next.RegOpensAt.Before(next.EndsAt) {
		return invalid("regOpensAt", "Registration must open before the event ends")
	}
	if next.RegClosesAt != nil {
		if next.RegClosesAt.After(next.EndsAt) {
			return invalid("regClosesAt", "Registration can't close after the event ends")
		}
		if next.RegOpensAt != nil && !next.RegClosesAt.After(*next.RegOpensAt) {
			return invalid("regClosesAt", "Registration must close after it opens")
		}
	}
	return nil
}

// checkPublishable lists what a published event must have.
func checkPublishable(e *Event) error {
	if e.Venue == nil && (e.OnlineURL == nil || *e.OnlineURL == "") {
		return invalid("venue.name", "Add a venue or an online link before publishing")
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// State changes
// ---------------------------------------------------------------------------------------------

// Publish moves a draft to published.
func (s *Service) Publish(ctx context.Context, a Actor, id bson.ObjectID) (*Event, string, error) {
	_, role, err := s.authorize(ctx, a, id, needAdmin)
	if err != nil {
		return nil, "", err
	}
	var out *Event
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		cur, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if cur.Deleted() {
			return ErrEventDeleted
		}
		if cur.Status != StatusDraft {
			return stateErr("not_draft", "Only drafts can be published")
		}
		now := s.now()
		if !cur.StartsAt.After(now) {
			return invalid("startsAt", "The start time has passed; move it to the future before publishing")
		}
		if err := checkPublishable(cur); err != nil {
			return err
		}
		next := *cur
		next.Status = StatusPublished
		next.EverPublished = true
		next.PublishedAt = &now
		if err := s.commit(tx, a, cur, &next, ActPublish, nil, nil); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	s.revalidate(ctx, out)
	return out, role, nil
}

func cleanReason(raw string) (*string, error) {
	r := cleanLine(raw)
	if len([]rune(r)) < 3 {
		return nil, invalid("reason", "Give a short reason (at least 3 characters)")
	}
	if len([]rune(r)) > MaxReason {
		return nil, invalid("reason", "Keep the reason under 500 characters")
	}
	return &r, nil
}

// Fan-out reasons (also the refundReason set on affected paid orders).
const (
	ReasonEventCancelled = "event_cancelled"
	ReasonEventDeleted   = "event_deleted"
)

// Cancel stops a published event. Ticket cancellation, refund flags and emails are done by the
// cancel_event_fanout job; sales stop as soon as this commits.
func (s *Service) Cancel(ctx context.Context, a Actor, id bson.ObjectID, rawReason string) (*Event, string, error) {
	_, role, err := s.authorize(ctx, a, id, needAdmin)
	if err != nil {
		return nil, "", err
	}
	reason, err := cleanReason(rawReason)
	if err != nil {
		return nil, "", err
	}
	var out *Event
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		cur, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if cur.Deleted() {
			return ErrEventDeleted
		}
		if cur.Status != StatusPublished {
			if cur.Status == StatusDraft {
				return stateErr("not_published", "Drafts can't be cancelled; delete the draft instead")
			}
			return stateErr("already_cancelled", "This event is already cancelled")
		}
		now := s.now()
		next := *cur
		next.Status = StatusCancelled
		next.CancelledAt = &now
		next.CancelReason = reason
		if err := s.commit(tx, a, cur, &next, ActCancel, reason, nil); err != nil {
			return err
		}
		if _, err := jobs.Enqueue(tx, s.D, JobCancelFanout, bson.M{"eventId": id, "reason": ReasonEventCancelled}, now); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	s.revalidate(ctx, out)
	return out, role, nil
}

// Delete soft-deletes an event. Its orders, tickets and history are kept; a published event's
// tickets are cancelled by the fan-out job. The slug stays reserved.
func (s *Service) Delete(ctx context.Context, a Actor, id bson.ObjectID, rawReason string) (*Event, string, error) {
	_, role, err := s.authorize(ctx, a, id, needAdmin)
	if err != nil {
		return nil, "", err
	}
	reason, err := cleanReason(rawReason)
	if err != nil {
		return nil, "", err
	}
	var out *Event
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		cur, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if cur.Deleted() {
			return ErrEventDeleted
		}
		now := s.now()
		next := *cur
		next.DeletedAt = &now
		next.DeletedBy = &a.UserID
		next.DeleteReason = reason
		if err := s.commit(tx, a, cur, &next, ActDelete, reason, nil); err != nil {
			return err
		}
		if cur.Status == StatusPublished {
			if _, err := jobs.Enqueue(tx, s.D, JobCancelFanout, bson.M{"eventId": id, "reason": ReasonEventDeleted}, now); err != nil {
				return err
			}
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	s.revalidate(ctx, out)
	return out, role, nil
}

// Restore undeletes an event (super-admin only). An event that was published when deleted
// comes back cancelled, because the fan-out has already cancelled its tickets.
func (s *Service) Restore(ctx context.Context, a Actor, id bson.ObjectID) (*Event, string, error) {
	_, role, err := s.authorize(ctx, a, id, needRestore)
	if err != nil {
		return nil, "", err
	}
	var out *Event
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		cur, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if !cur.Deleted() {
			return ErrNotDeleted
		}
		now := s.now()
		next := *cur
		next.DeletedAt, next.DeletedBy, next.DeleteReason = nil, nil, nil
		if cur.Status == StatusPublished {
			r := "Cancelled when the event was deleted"
			next.Status = StatusCancelled
			next.CancelledAt = &now
			next.CancelReason = &r
		}
		if err := s.commit(tx, a, cur, &next, ActRestore, nil, nil); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	s.revalidate(ctx, out)
	return out, role, nil
}

// ---------------------------------------------------------------------------------------------
// Cover image
// ---------------------------------------------------------------------------------------------

// SetCover processes an uploaded image, stores its variants and makes it the event's cover.
func (s *Service) SetCover(ctx context.Context, a Actor, id bson.ObjectID, data []byte) (*Event, string, error) {
	cur, role, err := s.authorize(ctx, a, id, needEditDetails)
	if err != nil {
		return nil, "", err
	}
	if cur.Status == StatusCancelled {
		return nil, "", ErrEventCancelled
	}
	if s.Store == nil {
		return nil, "", ErrUploadsDisabled
	}
	p, err := media.ProcessCover(ctx, data)
	if err != nil {
		return nil, "", err
	}
	mediaID, err := media.SaveCover(ctx, s.D, s.Store, id, a.UserID, p, s.now())
	if err != nil {
		return nil, "", err
	}
	var out *Event
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		cur, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if cur.Deleted() {
			return ErrEventDeleted
		}
		if cur.Status == StatusCancelled {
			return ErrEventCancelled
		}
		if err := media.Attach(tx, s.D, mediaID, id, s.now()); err != nil {
			return err
		}
		next := *cur
		next.Cover = &Cover{MediaID: mediaID, Width: p.Width, Height: p.Height}
		if err := s.commit(tx, a, cur, &next, ActCover, nil, nil); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, "", err // the pending media row is swept later
	}
	s.revalidate(ctx, out)
	return out, role, nil
}

// ClearCover removes the cover (the stored images are kept for the history).
func (s *Service) ClearCover(ctx context.Context, a Actor, id bson.ObjectID) (*Event, string, error) {
	_, role, err := s.authorize(ctx, a, id, needEditDetails)
	if err != nil {
		return nil, "", err
	}
	var out *Event
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		cur, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if cur.Deleted() {
			return ErrEventDeleted
		}
		if cur.Status == StatusCancelled {
			return ErrEventCancelled
		}
		if cur.Cover == nil {
			out = cur
			return nil
		}
		next := *cur
		next.Cover = nil
		if err := s.commit(tx, a, cur, &next, ActCover, nil, nil); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	s.revalidate(ctx, out)
	return out, role, nil
}
