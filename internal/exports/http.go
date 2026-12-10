package exports

import (
	"net/http"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/audit"
	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/httpx"
	"gonext/internal/logx"
	"gonext/internal/ratelimit"
)

// Limit rate-limits exports per client IP; a per-user limit applies too.
var Limit = httpx.Limit(ratelimit.Rule{Bucket: "export", Limit: 30, Window: 10 * time.Minute})

var errAdminsOnly = httpx.Err(http.StatusForbidden, "insufficient_role", "Only event admins can export data")

func caller(r *http.Request) (events.Actor, error) {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return events.Actor{}, err
	}
	ip := ""
	if cfg, err := config.LoadCore(); err == nil {
		ip = httpx.ClientIP(r, cfg.TrustedProxies).String()
	}
	a := events.Actor{UserID: p.UserID, SuperAdmin: p.State.SuperAdmin, IP: ip}
	d, err := db.DB()
	if err != nil {
		return a, err
	}
	if !ratelimit.Hit(r.Context(), d, ratelimit.Rule{Bucket: "export_user", Limit: 20, Window: 10 * time.Minute}, "user:"+p.UserID.Hex(), time.Now()).Allowed {
		return a, httpx.Err(http.StatusTooManyRequests, "rate_limited", "Too many exports; try again in a few minutes")
	}
	return a, nil
}

// adminEvent authorizes an event admin (404 for non-members, 403 for coordinators).
func adminEvent(r *http.Request, a events.Actor) (*events.Event, error) {
	es, err := events.Shared()
	if err != nil {
		return nil, auth.ErrServiceMisconfigure
	}
	id, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		return nil, httpx.ErrNotFound
	}
	e, role, err := es.Get(r.Context(), a, id)
	if err != nil {
		return nil, events.MapError(err)
	}
	if role != events.RoleAdmin && role != events.RoleSuperAdmin {
		return nil, errAdminsOnly
	}
	return e, nil
}

func record(r *http.Request, a events.Actor, target any, details bson.M) error {
	d, err := db.DB()
	if err != nil {
		return err
	}
	return audit.Write(r.Context(), d, audit.Entry{ActorID: a.UserID, Action: "export", TargetType: "event", TargetID: target, Details: details, IP: a.IP})
}

func attachment(w http.ResponseWriter, contentType, name string) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
}

// streamFailed logs an error after the response has started (the status is already sent; the
// truncated file is the signal).
func streamFailed(r *http.Request, err error) {
	logx.L(r.Context()).Error("export stream failed", "err", err)
}

func stamp() string { return time.Now().In(ist).Format("20060102-1504") }

// HandleEvent: GET /api/manage/events/[id]/export?type=orders|tickets|invoices|receipts (CSV).
func HandleEvent(w http.ResponseWriter, r *http.Request) error {
	a, err := caller(r)
	if err != nil {
		return err
	}
	e, err := adminEvent(r, a)
	if err != nil {
		return err
	}
	kind := r.URL.Query().Get("type")
	if !ValidKind(kind) {
		e := httpx.Err(http.StatusUnprocessableEntity, "invalid", "type must be orders, tickets, invoices or receipts")
		e.Field = "type"
		return e
	}
	if err := record(r, a, e.ID, bson.M{"type": kind}); err != nil {
		return err
	}
	d, err := db.DB()
	if err != nil {
		return err
	}
	attachment(w, "text/csv; charset=utf-8", e.Slug+"-"+kind+"-"+stamp()+".csv")
	// A UTF-8 byte order mark so Excel reads names in any script correctly.
	if _, err := w.Write([]byte("\xEF\xBB\xBF")); err != nil {
		return nil
	}
	if err := WriteCSV(r.Context(), d, e.ID, kind, w); err != nil {
		streamFailed(r, err)
	}
	return nil
}

// HandleEventArchive: GET /api/manage/events/[id]/export/archive (zip of every dataset).
func HandleEventArchive(w http.ResponseWriter, r *http.Request) error {
	a, err := caller(r)
	if err != nil {
		return err
	}
	e, err := adminEvent(r, a)
	if err != nil {
		return err
	}
	if err := record(r, a, e.ID, bson.M{"type": "archive"}); err != nil {
		return err
	}
	d, err := db.DB()
	if err != nil {
		return err
	}
	attachment(w, "application/zip", e.Slug+"-export-"+stamp()+".zip")
	if err := WriteArchive(r.Context(), d, []events.Event{*e}, w); err != nil {
		streamFailed(r, err)
	}
	return nil
}

// HandleAll: GET /api/manage/export (zip of every event the caller administers; all events
// for a super-admin).
func HandleAll(w http.ResponseWriter, r *http.Request) error {
	a, err := caller(r)
	if err != nil {
		return err
	}
	d, err := db.DB()
	if err != nil {
		return err
	}
	evs, err := AdminEvents(r.Context(), d, a)
	if err != nil {
		return err
	}
	if len(evs) == 0 {
		return errAdminsOnly
	}
	ids := make(bson.A, 0, len(evs))
	for _, e := range evs {
		ids = append(ids, e.ID)
	}
	if err := record(r, a, nil, bson.M{"type": "all", "eventIds": ids}); err != nil {
		return err
	}
	attachment(w, "application/zip", "gonext-export-"+stamp()+".zip")
	if err := WriteArchive(r.Context(), d, evs, w); err != nil {
		streamFailed(r, err)
	}
	return nil
}
