// Package adminusers is the super-admin user directory (plan Phase 6): search users and change
// their platform flags (super-admin, disabled, may create events).
//
//   - Every route needs a super-admin (who must have TOTP, enforced by auth.Authenticate).
//   - Promoting, demoting or disabling also needs a recent step-up (password re-check).
//   - The last active super-admin can't be demoted or disabled, and nobody can disable
//     themselves (auth.SetSuperAdminFlags, guarded against write skew).
//   - Disabling revokes every session of the user at once; every change is audited.
package adminusers

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/audit"
	"gonext/internal/auth"
	"gonext/internal/db"
	"gonext/internal/httpx"
	"gonext/internal/ratelimit"
)

// Limit rate-limits the admin routes per client IP.
var Limit = httpx.Limit(ratelimit.Rule{Bucket: "admin_users", Limit: 120, Window: time.Minute})

var (
	errForbidden  = httpx.Err(http.StatusForbidden, "forbidden", "Only super-admins can manage users")
	errAnonymised = httpx.Err(http.StatusConflict, "anonymised", "This account was deleted and can't be changed")
)

// Row is a user in the directory.
type Row struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Email           string     `json:"email"`
	Phone           string     `json:"phone,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	EmailVerified   bool       `json:"emailVerified"`
	IsSuperAdmin    bool       `json:"isSuperAdmin"`
	CanCreateEvents bool       `json:"canCreateEvents"`
	Disabled        bool       `json:"disabled"`
	Stub            bool       `json:"stub"`
	TOTPEnabled     bool       `json:"totpEnabled"`
	Anonymised      bool       `json:"anonymised"`
	AnonymisedAt    *time.Time `json:"-"`
}

func row(u *auth.User) Row {
	r := Row{ID: u.ID.Hex(), Name: u.Name, Email: u.Email, CreatedAt: u.CreatedAt, EmailVerified: u.EmailVerifiedAt != nil,
		IsSuperAdmin: u.IsSuperAdmin, CanCreateEvents: u.CanCreateEvents, Disabled: u.Disabled, Stub: u.Stub,
		TOTPEnabled: u.TOTPEnabled(), Anonymised: u.AnonymisedAt != nil}
	if u.Phone != nil {
		r.Phone = *u.Phone
	}
	return r
}

// Filters for the directory.
var filters = map[string]bson.M{
	"":           {},
	"superadmin": {"isSuperAdmin": true},
	"creators":   {"canCreateEvents": true},
	"disabled":   {"disabled": true},
	"stub":       {"stub": true},
}

const pageSize = 50

// List searches users by email or name (literal, case-insensitive), newest first, paged by an
// _id cursor.
func List(ctx context.Context, d *mongo.Database, q, filter, cursor string) ([]Row, string, error) {
	base, ok := filters[filter]
	if !ok {
		base = bson.M{}
	}
	f := bson.M{}
	for k, v := range base {
		f[k] = v
	}
	if q = strings.TrimSpace(q); q != "" {
		if len(q) > 100 {
			q = q[:100]
		}
		re := regexp.QuoteMeta(q)
		f["$or"] = bson.A{
			bson.M{"email": bson.M{"$regex": re, "$options": "i"}},
			bson.M{"name": bson.M{"$regex": re, "$options": "i"}},
		}
	}
	if cursor != "" {
		if id, err := bson.ObjectIDFromHex(cursor); err == nil {
			f["_id"] = bson.M{"$lt": id}
		}
	}
	cur, err := d.Collection(db.CollUsers).Find(ctx, f, options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).SetLimit(pageSize+1).
		SetProjection(bson.M{"passwordHash": 0, "recoveryCodeHashes": 0, "totpPendingSecretEnc": 0}))
	if err != nil {
		return nil, "", err
	}
	var us []auth.User
	if err := cur.All(ctx, &us); err != nil {
		return nil, "", err
	}
	next := ""
	if len(us) > pageSize {
		us = us[:pageSize]
		next = us[pageSize-1].ID.Hex()
	}
	out := make([]Row, 0, len(us))
	for i := range us {
		out = append(out, row(&us[i]))
	}
	return out, next, nil
}

// Patch is a change to a user's flags; nil fields are unchanged.
type Patch struct {
	IsSuperAdmin    *bool `json:"isSuperAdmin"`
	Disabled        *bool `json:"disabled"`
	CanCreateEvents *bool `json:"canCreateEvents"`
}

func superAdmin(r *http.Request) (*auth.Principal, *auth.Service, *mongo.Database, error) {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return nil, nil, nil, err
	}
	if !p.State.SuperAdmin {
		return nil, nil, nil, errForbidden
	}
	svc, err := auth.Shared()
	if err != nil {
		return nil, nil, nil, auth.ErrServiceMisconfigure
	}
	d, err := db.DB()
	if err != nil {
		return nil, nil, nil, err
	}
	return p, svc, d, nil
}

// HandleList: GET /api/admin/users?q=&filter=&cursor= (super-admins).
func HandleList(w http.ResponseWriter, r *http.Request) error {
	_, _, d, err := superAdmin(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	rows, next, err := List(r.Context(), d, q.Get("q"), q.Get("filter"), q.Get("cursor"))
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"users": rows, "nextCursor": next})
	return nil
}

// HandlePatch: PATCH /api/admin/users/[id] {isSuperAdmin?, disabled?, canCreateEvents?}
// (super-admins; step-up for isSuperAdmin and disabled).
func HandlePatch(w http.ResponseWriter, r *http.Request) error {
	p, svc, d, err := superAdmin(r)
	if err != nil {
		return err
	}
	target, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	var in Patch
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	if in.IsSuperAdmin == nil && in.Disabled == nil && in.CanCreateEvents == nil {
		return httpx.Err(http.StatusUnprocessableEntity, "invalid", "Nothing to change")
	}
	var u auth.User
	if err := d.Collection(db.CollUsers).FindOne(r.Context(), bson.M{"_id": target}).Decode(&u); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return httpx.ErrNotFound
		}
		return err
	}
	if u.AnonymisedAt != nil {
		return errAnonymised
	}
	if in.IsSuperAdmin != nil || in.Disabled != nil {
		if err := auth.RequireStepUp(r.Context(), svc, p); err != nil {
			return auth.MapError(err)
		}
		if err := svc.SetSuperAdminFlags(r.Context(), p.UserID, target, in.IsSuperAdmin, in.Disabled); err != nil {
			return auth.MapError(err)
		}
	}
	if in.CanCreateEvents != nil {
		if _, err := d.Collection(db.CollUsers).UpdateOne(r.Context(), bson.M{"_id": target},
			bson.M{"$set": bson.M{"canCreateEvents": *in.CanCreateEvents}}); err != nil {
			return err
		}
		auth.InvalidateState(target)
	}
	if in.Disabled != nil && *in.Disabled {
		if _, err := auth.RevokeAllForUser(r.Context(), d, target, bson.ObjectID{}, time.Now().UTC()); err != nil {
			return err
		}
	}
	details := bson.M{}
	for k, v := range map[string]*bool{"isSuperAdmin": in.IsSuperAdmin, "disabled": in.Disabled, "canCreateEvents": in.CanCreateEvents} {
		if v != nil {
			details[k] = *v
		}
	}
	if err := audit.Write(r.Context(), d, audit.Entry{ActorID: p.UserID, Action: "user_flags_changed", TargetType: "user", TargetID: target,
		Details: details, IP: auth.MetaFrom(r).IP}); err != nil {
		return err
	}
	if err := d.Collection(db.CollUsers).FindOne(r.Context(), bson.M{"_id": target}).Decode(&u); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user": row(&u)})
	return nil
}
