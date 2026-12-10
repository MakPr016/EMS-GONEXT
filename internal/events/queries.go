package events

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/jobs"
)

// ---------------------------------------------------------------------------------------------
// Public
// ---------------------------------------------------------------------------------------------

// PublicPage is one page of upcoming events.
type PublicPage struct {
	Events     []PublicView `json:"events"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

// ListPublic lists published, not-deleted events that have not ended, soonest first.
// The cursor is "<startsAt unix ms>_<id hex>".
func (s *Service) ListPublic(ctx context.Context, cursor string, limit int) (*PublicPage, error) {
	if limit <= 0 || limit > 48 {
		limit = 24
	}
	f := bson.M{"status": StatusPublished, "deletedAt": nil, "endsAt": bson.M{"$gt": s.now()}}
	if cursor != "" {
		ms, hex, ok := strings.Cut(cursor, "_")
		n, err1 := strconv.ParseInt(ms, 10, 64)
		oid, err2 := bson.ObjectIDFromHex(hex)
		if !ok || err1 != nil || err2 != nil {
			return nil, invalid("cursor", "Invalid cursor")
		}
		t := time.UnixMilli(n).UTC()
		f["$or"] = bson.A{
			bson.M{"startsAt": bson.M{"$gt": t}},
			bson.M{"startsAt": t, "_id": bson.M{"$gt": oid}},
		}
	}
	cur, err := s.coll().Find(ctx, f, options.Find().
		SetSort(bson.D{{Key: "startsAt", Value: 1}, {Key: "_id", Value: 1}}).
		SetLimit(int64(limit+1)).
		SetProjection(bson.M{"descriptionMd": 0}))
	if err != nil {
		return nil, err
	}
	var evs []Event
	if err := cur.All(ctx, &evs); err != nil {
		return nil, err
	}
	page := &PublicPage{Events: []PublicView{}}
	if len(evs) > limit {
		last := evs[limit-1]
		page.NextCursor = strconv.FormatInt(last.StartsAt.UnixMilli(), 10) + "_" + last.ID.Hex()
		evs = evs[:limit]
	}
	for i := range evs {
		page.Events = append(page.Events, Public(&evs[i], s.MediaCfg, false))
	}
	return page, nil
}

// GetPublic returns a published or cancelled (not deleted) event by slug.
func (s *Service) GetPublic(ctx context.Context, slug string) (*Event, error) {
	if !SlugPattern.MatchString(slug) {
		return nil, ErrNotFound
	}
	var e Event
	err := s.coll().FindOne(ctx, bson.M{"slug": slug, "deletedAt": nil,
		"status": bson.M{"$in": bson.A{StatusPublished, StatusCancelled}}}).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// Availability is the uncached, per-request part of the public page.
type Availability struct {
	Status           string `json:"status"`
	SeatsLeft        int    `json:"seatsLeft"`
	SoldOut          bool   `json:"soldOut"`
	RegistrationOpen bool   `json:"registrationOpen"`
	OpensAt          string `json:"opensAt,omitempty"`
	Ended            bool   `json:"ended"`
	MaxPerOrder      int    `json:"maxPerOrder"`
	PricePaise       int64  `json:"pricePaise"`
}

// AvailabilityOf reports seats and registration state.
func (s *Service) AvailabilityOf(e *Event) Availability {
	now := s.now()
	a := Availability{Status: e.Status, SeatsLeft: e.SeatsLeft(), Ended: !now.Before(e.EndsAt), MaxPerOrder: e.MaxPerOrder, PricePaise: e.PricePaise}
	a.SoldOut = a.SeatsLeft == 0
	a.RegistrationOpen = e.RegistrationOpen(now) && !a.SoldOut
	if e.RegOpensAt != nil && now.Before(*e.RegOpensAt) {
		a.OpensAt = e.RegOpensAt.Format(time.RFC3339)
	}
	return a
}

// ---------------------------------------------------------------------------------------------
// Management lists
// ---------------------------------------------------------------------------------------------

// ListItem is an event row in /manage.
type ListItem struct {
	ID        string     `json:"id"`
	Slug      string     `json:"slug"`
	Title     string     `json:"title"`
	Status    string     `json:"status"`
	StartsAt  time.Time  `json:"startsAt"`
	Timezone  string     `json:"timezone"`
	Cover     *CoverView `json:"cover"`
	Capacity  int        `json:"capacity"`
	SoldCount int        `json:"soldCount"`
	Role      string     `json:"role"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

// ManagedList is the /manage listing.
type ManagedList struct {
	Events    []ListItem `json:"events"`
	CanCreate bool       `json:"canCreate"`
}

// ListManaged lists the events the caller manages. scope "deleted" lists deleted events: all of
// them for a super-admin, otherwise those where the caller is an admin.
func (s *Service) ListManaged(ctx context.Context, a Actor, scope string) (*ManagedList, error) {
	canCreate, err := s.CanCreate(ctx, a.UserID)
	if err != nil {
		return nil, err
	}
	deleted := scope == "deleted"
	f := bson.M{"deletedAt": nil}
	if deleted {
		f = bson.M{"deletedAt": bson.M{"$ne": nil}}
	}
	roles := map[bson.ObjectID]string{}
	if !a.SuperAdmin {
		mf := bson.M{"userId": a.UserID}
		if deleted {
			mf["role"] = RoleAdmin
		}
		cur, err := s.D.Collection(db.CollEventMembers).Find(ctx, mf)
		if err != nil {
			return nil, err
		}
		var ms []Member
		if err := cur.All(ctx, &ms); err != nil {
			return nil, err
		}
		ids := make([]bson.ObjectID, 0, len(ms))
		for _, m := range ms {
			roles[m.EventID] = m.Role
			ids = append(ids, m.EventID)
		}
		f["_id"] = bson.M{"$in": ids}
	}
	sort := bson.D{{Key: "startsAt", Value: -1}}
	if deleted {
		sort = bson.D{{Key: "deletedAt", Value: -1}}
	}
	cur, err := s.coll().Find(ctx, f, options.Find().SetSort(sort).SetLimit(500).SetProjection(bson.M{"descriptionMd": 0}))
	if err != nil {
		return nil, err
	}
	var evs []Event
	if err := cur.All(ctx, &evs); err != nil {
		return nil, err
	}
	out := &ManagedList{Events: []ListItem{}, CanCreate: canCreate}
	for i := range evs {
		e := &evs[i]
		role := roles[e.ID]
		if a.SuperAdmin {
			role = RoleSuperAdmin
		}
		out.Events = append(out.Events, ListItem{
			ID: e.ID.Hex(), Slug: e.Slug, Title: e.Title, Status: e.Status, StartsAt: e.StartsAt, Timezone: e.Timezone,
			Cover: coverView(e.Cover, s.MediaCfg), Capacity: e.Capacity, SoldCount: e.SoldCount, Role: role, DeletedAt: e.DeletedAt,
		})
	}
	return out, nil
}

// ---------------------------------------------------------------------------------------------
// History
// ---------------------------------------------------------------------------------------------

// RevisionView is a revision in the history timeline.
type RevisionView struct {
	Version   int       `json:"version"`
	Action    string    `json:"action"`
	ActorID   string    `json:"actorId,omitempty"`
	ActorName string    `json:"actorName,omitempty"`
	At        time.Time `json:"at"`
	Changes   []Change  `json:"changes"`
	Reason    string    `json:"reason,omitempty"`
	Snapshot  bson.M    `json:"snapshot,omitempty"`
}

// HistoryPage is a page of revisions, newest first.
type HistoryPage struct {
	Revisions []RevisionView `json:"revisions"`
	Before    int            `json:"before,omitempty"` // pass as ?before= for the next page
	Members   []MemberRef    `json:"members"`          // names for user IDs in member changes
}

// MemberRef names a user referenced by a revision.
type MemberRef struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
}

// History lists revisions (team members; for deleted events, admins and super-admins).
func (s *Service) History(ctx context.Context, a Actor, id bson.ObjectID, before, limit int) (*HistoryPage, error) {
	if _, _, err := s.authorize(ctx, a, id, needView); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	f := bson.M{"eventId": id}
	if before > 0 {
		f["version"] = bson.M{"$lt": before}
	}
	cur, err := s.D.Collection(db.CollEventRevisions).Find(ctx, f, options.Find().
		SetSort(bson.D{{Key: "version", Value: -1}}).SetLimit(int64(limit)).SetProjection(bson.M{"snapshot": 0}))
	if err != nil {
		return nil, err
	}
	var revs []Revision
	if err := cur.All(ctx, &revs); err != nil {
		return nil, err
	}
	page := &HistoryPage{Revisions: []RevisionView{}, Members: []MemberRef{}}
	ids := []bson.ObjectID{}
	seen := map[bson.ObjectID]bool{}
	addID := func(id bson.ObjectID) {
		if !id.IsZero() && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, r := range revs {
		if r.ActorID != nil {
			addID(*r.ActorID)
		}
		for _, c := range r.Changes {
			if c.Field != "member" {
				continue
			}
			for _, v := range []any{c.From, c.To} {
				if m, ok := plain(v).(map[string]any); ok {
					if h, ok := m["userId"].(string); ok {
						if oid, err := bson.ObjectIDFromHex(h); err == nil {
							addID(oid)
						}
					}
				}
			}
		}
	}
	names, err := s.userBasics(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		page.Members = append(page.Members, MemberRef{UserID: id.Hex(), Name: names[id].Name})
	}
	for _, r := range revs {
		page.Revisions = append(page.Revisions, revisionView(r, names))
	}
	if len(revs) == limit {
		page.Before = revs[len(revs)-1].Version
	}
	return page, nil
}

func revisionView(r Revision, names map[bson.ObjectID]userBasic) RevisionView {
	v := RevisionView{Version: r.Version, Action: r.Action, At: r.At, Changes: normalizeChanges(r.Changes)}
	if r.ActorID != nil {
		v.ActorID = r.ActorID.Hex()
		v.ActorName = names[*r.ActorID].Name
	}
	if r.Reason != nil {
		v.Reason = *r.Reason
	}
	return v
}

// normalizeChanges turns BSON documents decoded into `any` (bson.D) into maps for JSON.
func normalizeChanges(cs []Change) []Change {
	out := make([]Change, 0, len(cs))
	for _, c := range cs {
		out = append(out, Change{Field: c.Field, From: plain(c.From), To: plain(c.To)})
	}
	return out
}

func plain(v any) any {
	switch t := v.(type) {
	case bson.D:
		m := map[string]any{}
		for _, e := range t {
			m[e.Key] = plain(e.Value)
		}
		return m
	case bson.M:
		m := map[string]any{}
		for k, e := range t {
			m[k] = plain(e)
		}
		return m
	case bson.A:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = plain(e)
		}
		return out
	default:
		return v
	}
}

// Revision returns one revision with its full snapshot.
func (s *Service) Revision(ctx context.Context, a Actor, id bson.ObjectID, version int) (*RevisionView, error) {
	if _, _, err := s.authorize(ctx, a, id, needView); err != nil {
		return nil, err
	}
	var r Revision
	err := s.D.Collection(db.CollEventRevisions).FindOne(ctx, bson.M{"eventId": id, "version": version}).Decode(&r)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var actor []bson.ObjectID
	if r.ActorID != nil {
		actor = append(actor, *r.ActorID)
	}
	names, err := s.userBasics(ctx, actor)
	if err != nil {
		return nil, err
	}
	v := revisionView(r, names)
	snap := bson.M{}
	for k, val := range r.Snapshot {
		snap[k] = plain(val)
	}
	v.Snapshot = snap
	return &v, nil
}

// Jobs lists the event's recent background jobs (fan-out progress).
func (s *Service) Jobs(ctx context.Context, a Actor, id bson.ObjectID) ([]jobs.Job, error) {
	if _, _, err := s.authorize(ctx, a, id, needView); err != nil {
		return nil, err
	}
	return jobs.ForEvent(ctx, s.D, id, 10)
}

// slugCache remembers recent public-slug lookups for the proxy (per process).
var slugCache sync.Map // slug -> slugEntry

type slugEntry struct {
	exists bool
	until  time.Time
}

// Slug lookup cache lifetimes: a just-published event may 404 for up to slugMissTTL, a
// just-deleted one keeps rendering its (streamed) not-found page for up to slugHitTTL.
const (
	slugHitTTL  = 10 * time.Second
	slugMissTTL = 5 * time.Second
)

// PublicSlugExists reports whether /events/<slug> has something to show (published or cancelled,
// not deleted). Used by the proxy to answer unknown slugs with a real 404 before the page starts
// streaming (with Cache Components a request-time notFound() can only produce a 200 + noindex).
func (s *Service) PublicSlugExists(ctx context.Context, slug string) (bool, error) {
	if !SlugPattern.MatchString(slug) {
		return false, nil
	}
	now := time.Now()
	if v, ok := slugCache.Load(slug); ok {
		if e := v.(slugEntry); now.Before(e.until) {
			return e.exists, nil
		}
	}
	n, err := s.coll().CountDocuments(ctx, bson.M{"slug": slug, "deletedAt": nil,
		"status": bson.M{"$in": bson.A{StatusPublished, StatusCancelled}}}, options.Count().SetLimit(1))
	if err != nil {
		return false, err
	}
	ttl := slugMissTTL
	if n > 0 {
		ttl = slugHitTTL
	}
	slugCache.Store(slug, slugEntry{exists: n > 0, until: now.Add(ttl)})
	return n > 0, nil
}

// forgetSlug drops a cached lookup after a change in this process.
func forgetSlug(slug string) { slugCache.Delete(slug) }
