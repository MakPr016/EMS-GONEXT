// Package events owns events, their teams and their change log (plan Phase 2).
//
// Every mutation of an event or its team goes through this package and runs in one transaction
// that bumps the event's version, appends an event_revisions row with the full post-change
// snapshot and a field-level diff, and writes an audit entry. If the log cannot be written, the
// change does not happen.
package events

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/config"
	"gonext/internal/media"
)

// Status values.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusCancelled = "cancelled"
)

// Roles on an event. RoleSuperAdmin is not stored; it is how a super-admin's access is reported.
const (
	RoleAdmin       = "admin"
	RoleCoordinator = "coordinator"
	RoleSuperAdmin  = "superadmin"
)

// Revision actions.
const (
	ActCreate        = "create"
	ActUpdate        = "update"
	ActCover         = "cover"
	ActPublish       = "publish"
	ActCancel        = "cancel"
	ActDelete        = "delete"
	ActRestore       = "restore"
	ActMemberAdded   = "member_added"
	ActMemberChanged = "member_role_changed"
	ActMemberRemoved = "member_removed"
)

// RevisionSchemaV is the current event_revisions document shape.
const RevisionSchemaV = 1

// Limits.
const (
	MaxTitle       = 140
	MaxSummary     = 300
	MaxDescription = 50 * 1024
	MaxURL         = 2048
	MaxCapacity    = 1_000_000
	MaxPricePaise  = 10_00_000_00 // ₹10,00,000
	MinPricePaise  = 100          // ₹1 (0 = free)
	MaxPerOrderCap = 20
	MaxPerUserCap  = 100
	MaxReason      = 500
)

// Venue is an in-person location.
type Venue struct {
	Name    string `bson:"name" json:"name"`
	Address string `bson:"address" json:"address"`
	MapURL  string `bson:"mapUrl,omitempty" json:"mapUrl,omitempty"`
}

// Cover is the event's banner image (see internal/media).
type Cover struct {
	MediaID string `bson:"mediaId" json:"mediaId"`
	Width   int    `bson:"width" json:"width"`
	Height  int    `bson:"height" json:"height"`
}

// Event is an events document.
type Event struct {
	ID            bson.ObjectID  `bson:"_id"`
	Slug          string         `bson:"slug"`
	Title         string         `bson:"title"`
	Summary       string         `bson:"summary"`
	DescriptionMd string         `bson:"descriptionMd"`
	Cover         *Cover         `bson:"cover"`
	Venue         *Venue         `bson:"venue"`
	OnlineURL     *string        `bson:"onlineUrl"`
	Status        string         `bson:"status"`
	EverPublished bool           `bson:"everPublished"`
	StartsAt      time.Time      `bson:"startsAt"`
	EndsAt        time.Time      `bson:"endsAt"`
	Timezone      string         `bson:"timezone"`
	PricePaise    int64          `bson:"pricePaise"`
	Currency      string         `bson:"currency"`
	Capacity      int            `bson:"capacity"`
	SoldCount     int            `bson:"soldCount"`
	ReservedCount int            `bson:"reservedCount"`
	MaxPerOrder   int            `bson:"maxPerOrder"`
	MaxPerUser    int            `bson:"maxPerUser"`
	RegOpensAt    *time.Time     `bson:"regOpensAt"`
	RegClosesAt   *time.Time     `bson:"regClosesAt"`
	Version       int            `bson:"version"`
	CreatedBy     bson.ObjectID  `bson:"createdBy"`
	UpdatedBy     bson.ObjectID  `bson:"updatedBy"`
	CreatedAt     time.Time      `bson:"createdAt"`
	UpdatedAt     time.Time      `bson:"updatedAt"`
	PublishedAt   *time.Time     `bson:"publishedAt"`
	CancelledAt   *time.Time     `bson:"cancelledAt"`
	CancelReason  *string        `bson:"cancelReason"`
	DeletedAt     *time.Time     `bson:"deletedAt"`
	DeletedBy     *bson.ObjectID `bson:"deletedBy"`
	DeleteReason  *string        `bson:"deleteReason"`
}

// Deleted reports whether the event is soft-deleted.
func (e *Event) Deleted() bool { return e.DeletedAt != nil }

// SeatsLeft is capacity minus sold and held seats (never negative).
func (e *Event) SeatsLeft() int {
	n := e.Capacity - e.SoldCount - e.ReservedCount
	if n < 0 {
		return 0
	}
	return n
}

// Location returns the event's timezone (UTC if it cannot be loaded).
func (e *Event) Location() *time.Location {
	if l, err := time.LoadLocation(e.Timezone); err == nil {
		return l
	}
	return time.UTC
}

// RegistrationOpen reports whether tickets can be requested at now (Phase 3 adds orders).
func (e *Event) RegistrationOpen(now time.Time) bool {
	if e.Status != StatusPublished || e.Deleted() || !now.Before(e.EndsAt) {
		return false
	}
	if e.RegOpensAt != nil && now.Before(*e.RegOpensAt) {
		return false
	}
	if e.RegClosesAt != nil && !now.Before(*e.RegClosesAt) {
		return false
	}
	return true
}

// Member is an event_members document.
type Member struct {
	ID      bson.ObjectID `bson:"_id"`
	EventID bson.ObjectID `bson:"eventId"`
	UserID  bson.ObjectID `bson:"userId"`
	Role    string        `bson:"role"`
	AddedBy bson.ObjectID `bson:"addedBy"`
	AddedAt time.Time     `bson:"addedAt"`
}

// Change is one field of a revision diff. From/To are omitted for long text (descriptionMd):
// the UI diffs the two snapshots instead.
type Change struct {
	Field string `bson:"field" json:"field"`
	From  any    `bson:"from,omitempty" json:"from,omitempty"`
	To    any    `bson:"to,omitempty" json:"to,omitempty"`
}

// Revision is an event_revisions document.
type Revision struct {
	ID       bson.ObjectID  `bson:"_id,omitempty"`
	EventID  bson.ObjectID  `bson:"eventId"`
	Version  int            `bson:"version"`
	Action   string         `bson:"action"`
	ActorID  *bson.ObjectID `bson:"actorId"`
	At       time.Time      `bson:"at"`
	Snapshot bson.M         `bson:"snapshot"`
	Changes  []Change       `bson:"changes"`
	Reason   *string        `bson:"reason"`
	SchemaV  int            `bson:"schemaV"`
}

// ---------------------------------------------------------------------------------------------
// Snapshots and diffs
// ---------------------------------------------------------------------------------------------

// snapshotFields is the ordered list of fields recorded in revisions. Seat counters are left
// out: they change with every order and are reconstructed from orders and tickets.
var snapshotFields = []string{
	"slug", "title", "summary", "descriptionMd", "cover", "venue", "onlineUrl", "status",
	"startsAt", "endsAt", "timezone", "pricePaise", "currency", "capacity", "maxPerOrder",
	"maxPerUser", "regOpensAt", "regClosesAt", "cancelReason", "deletedAt", "deleteReason",
}

// fieldValues flattens the snapshot fields to comparable, JSON-friendly values.
func fieldValues(e *Event) map[string]any {
	ts := func(t *time.Time) any {
		if t == nil {
			return nil
		}
		return t.UTC().Format(time.RFC3339)
	}
	str := func(s *string) any {
		if s == nil {
			return nil
		}
		return *s
	}
	var cover, venue any
	if e.Cover != nil {
		cover = e.Cover.MediaID
	}
	if e.Venue != nil {
		venue = map[string]any{"name": e.Venue.Name, "address": e.Venue.Address, "mapUrl": e.Venue.MapURL}
	}
	s, en := e.StartsAt, e.EndsAt
	return map[string]any{
		"slug": e.Slug, "title": e.Title, "summary": e.Summary, "descriptionMd": e.DescriptionMd,
		"cover": cover, "venue": venue, "onlineUrl": str(e.OnlineURL), "status": e.Status,
		"startsAt": ts(&s), "endsAt": ts(&en), "timezone": e.Timezone, "pricePaise": e.PricePaise,
		"currency": e.Currency, "capacity": e.Capacity, "maxPerOrder": e.MaxPerOrder,
		"maxPerUser": e.MaxPerUser, "regOpensAt": ts(e.RegOpensAt), "regClosesAt": ts(e.RegClosesAt),
		"cancelReason": str(e.CancelReason), "deletedAt": ts(e.DeletedAt), "deleteReason": str(e.DeleteReason),
	}
}

// Snapshot is the revision snapshot of e.
func Snapshot(e *Event) bson.M {
	v := fieldValues(e)
	out := bson.M{}
	for _, f := range snapshotFields {
		out[f] = v[f]
	}
	return out
}

// Diff lists the snapshot fields that differ between before and after (before nil = all set
// fields of after).
func Diff(before, after *Event) []Change {
	var b map[string]any
	if before != nil {
		b = fieldValues(before)
	}
	a := fieldValues(after)
	out := []Change{}
	for _, f := range snapshotFields {
		var from any
		if b != nil {
			from = b[f]
		}
		to := a[f]
		if equalValues(from, to) {
			continue
		}
		c := Change{Field: f, From: from, To: to}
		if f == "descriptionMd" {
			c.From, c.To = nil, nil
		}
		out = append(out, c)
	}
	return out
}

func equalValues(a, b any) bool {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok || bok {
		if !aok || !bok || len(am) != len(bm) {
			return false
		}
		for k, v := range am {
			if bm[k] != v {
				return false
			}
		}
		return true
	}
	return a == b
}

// ---------------------------------------------------------------------------------------------
// API views
// ---------------------------------------------------------------------------------------------

// CoverView carries the URLs of a cover's rendered sizes.
type CoverView struct {
	MediaID string `json:"mediaId"`
	LG      string `json:"lg"`
	MD      string `json:"md"`
	OG      string `json:"og"`
}

func coverView(c *Cover, mcfg *config.Media) *CoverView {
	if c == nil {
		return nil
	}
	return &CoverView{
		MediaID: c.MediaID,
		LG:      media.URL(mcfg, media.Key(c.MediaID, "lg")),
		MD:      media.URL(mcfg, media.Key(c.MediaID, "md")),
		OG:      media.URL(mcfg, media.Key(c.MediaID, "og")),
	}
}

// PublicView is what anyone may see. It never includes onlineUrl or seat counters (seats left
// comes from the uncached availability endpoint).
type PublicView struct {
	ID            string     `json:"id"`
	Slug          string     `json:"slug"`
	Title         string     `json:"title"`
	Summary       string     `json:"summary"`
	DescriptionMd string     `json:"descriptionMd,omitempty"`
	Cover         *CoverView `json:"cover"`
	Venue         *Venue     `json:"venue"`
	Online        bool       `json:"online"`
	Status        string     `json:"status"`
	StartsAt      time.Time  `json:"startsAt"`
	EndsAt        time.Time  `json:"endsAt"`
	Timezone      string     `json:"timezone"`
	PricePaise    int64      `json:"pricePaise"`
	Currency      string     `json:"currency"`
	CancelReason  string     `json:"cancelReason,omitempty"`
}

// Public builds the public view (withDescription=false for listings).
func Public(e *Event, mcfg *config.Media, withDescription bool) PublicView {
	v := PublicView{
		ID: e.ID.Hex(), Slug: e.Slug, Title: e.Title, Summary: e.Summary, Cover: coverView(e.Cover, mcfg),
		Venue: e.Venue, Online: e.OnlineURL != nil && *e.OnlineURL != "", Status: e.Status,
		StartsAt: e.StartsAt, EndsAt: e.EndsAt, Timezone: e.Timezone, PricePaise: e.PricePaise, Currency: e.Currency,
	}
	if withDescription {
		v.DescriptionMd = e.DescriptionMd
	}
	if e.CancelReason != nil {
		v.CancelReason = *e.CancelReason
	}
	return v
}

// Capabilities tell the management UI which controls to enable. The server enforces them
// independently.
type Capabilities struct {
	EditDetails bool `json:"editDetails"`
	EditSales   bool `json:"editSales"`
	ChangeState bool `json:"changeState"`
	ManageTeam  bool `json:"manageTeam"`
	Restore     bool `json:"restore"`
}

// ManageView is the full event for its team.
type ManageView struct {
	ID            string       `json:"id"`
	Slug          string       `json:"slug"`
	Title         string       `json:"title"`
	Summary       string       `json:"summary"`
	DescriptionMd string       `json:"descriptionMd"`
	Cover         *CoverView   `json:"cover"`
	Venue         *Venue       `json:"venue"`
	OnlineURL     string       `json:"onlineUrl"`
	Status        string       `json:"status"`
	EverPublished bool         `json:"everPublished"`
	StartsAt      time.Time    `json:"startsAt"`
	EndsAt        time.Time    `json:"endsAt"`
	StartsAtLocal string       `json:"startsAtLocal"`
	EndsAtLocal   string       `json:"endsAtLocal"`
	Timezone      string       `json:"timezone"`
	PricePaise    int64        `json:"pricePaise"`
	Currency      string       `json:"currency"`
	Capacity      int          `json:"capacity"`
	SoldCount     int          `json:"soldCount"`
	ReservedCount int          `json:"reservedCount"`
	MaxPerOrder   int          `json:"maxPerOrder"`
	MaxPerUser    int          `json:"maxPerUser"`
	RegOpensAt    string       `json:"regOpensAtLocal"`
	RegClosesAt   string       `json:"regClosesAtLocal"`
	Version       int          `json:"version"`
	CreatedAt     time.Time    `json:"createdAt"`
	UpdatedAt     time.Time    `json:"updatedAt"`
	PublishedAt   *time.Time   `json:"publishedAt,omitempty"`
	CancelledAt   *time.Time   `json:"cancelledAt,omitempty"`
	CancelReason  string       `json:"cancelReason,omitempty"`
	DeletedAt     *time.Time   `json:"deletedAt,omitempty"`
	DeleteReason  string       `json:"deleteReason,omitempty"`
	Role          string       `json:"role"`
	Can           Capabilities `json:"can"`
}

// LocalLayout is the wall-clock format used for times in an event's timezone.
const LocalLayout = "2006-01-02T15:04"

func localStr(t *time.Time, loc *time.Location) string {
	if t == nil {
		return ""
	}
	return t.In(loc).Format(LocalLayout)
}

// Manage builds the management view for a caller with role.
func Manage(e *Event, role string, mcfg *config.Media) ManageView {
	loc := e.Location()
	s, en := e.StartsAt, e.EndsAt
	v := ManageView{
		ID: e.ID.Hex(), Slug: e.Slug, Title: e.Title, Summary: e.Summary, DescriptionMd: e.DescriptionMd,
		Cover: coverView(e.Cover, mcfg), Venue: e.Venue, Status: e.Status, EverPublished: e.EverPublished,
		StartsAt: e.StartsAt, EndsAt: e.EndsAt, StartsAtLocal: localStr(&s, loc), EndsAtLocal: localStr(&en, loc),
		Timezone: e.Timezone, PricePaise: e.PricePaise, Currency: e.Currency, Capacity: e.Capacity,
		SoldCount: e.SoldCount, ReservedCount: e.ReservedCount, MaxPerOrder: e.MaxPerOrder, MaxPerUser: e.MaxPerUser,
		RegOpensAt: localStr(e.RegOpensAt, loc), RegClosesAt: localStr(e.RegClosesAt, loc), Version: e.Version,
		CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt, PublishedAt: e.PublishedAt, CancelledAt: e.CancelledAt,
		DeletedAt: e.DeletedAt, Role: role, Can: capabilitiesFor(e, role),
	}
	if e.OnlineURL != nil {
		v.OnlineURL = *e.OnlineURL
	}
	if e.CancelReason != nil {
		v.CancelReason = *e.CancelReason
	}
	if e.DeleteReason != nil {
		v.DeleteReason = *e.DeleteReason
	}
	return v
}

func capabilitiesFor(e *Event, role string) Capabilities {
	admin := role == RoleAdmin || role == RoleSuperAdmin
	coord := admin || role == RoleCoordinator
	if e.Deleted() {
		return Capabilities{Restore: role == RoleSuperAdmin}
	}
	editable := e.Status != StatusCancelled
	return Capabilities{
		EditDetails: coord && editable,
		EditSales:   admin && editable,
		ChangeState: admin,
		ManageTeam:  admin,
	}
}
