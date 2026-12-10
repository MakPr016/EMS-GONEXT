package tickets

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/events"
	"gonext/internal/httpx"
	"gonext/internal/logx"
	"gonext/internal/ratelimit"
)

// Route rate limits (per client IP).
var (
	LimitRead    = httpx.Limit(ratelimit.Rule{Bucket: "ticket_read", Limit: 240, Window: time.Minute})
	LimitFile    = httpx.Limit(ratelimit.Rule{Bucket: "ticket_file", Limit: 60, Window: time.Minute})
	LimitCheckin = httpx.Limit(ratelimit.Rule{Bucket: "checkin", Limit: 1200, Window: time.Minute})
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
		logx.L(ctx).Error("tickets unavailable", "err", err)
		return nil, httpx.Err(http.StatusServiceUnavailable, "tickets_unavailable", "Tickets are not configured")
	}
	return s, nil
}

// MapError converts service errors to API errors.
func MapError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound):
		return httpx.ErrNotFound
	case errors.Is(err, ErrEventNotActive):
		return httpx.Err(http.StatusConflict, "event_not_active", ErrEventNotActive.Error())
	case errors.Is(err, ErrNotCheckedIn):
		return httpx.Err(http.StatusConflict, "not_checked_in", ErrNotCheckedIn.Error())
	case errors.Is(err, ErrNoEntry):
		return httpx.Err(http.StatusConflict, "ticket_not_usable", ErrNoEntry.Error())
	case errors.Is(err, ErrAdminsOnly):
		return httpx.Err(http.StatusForbidden, "insufficient_role", ErrAdminsOnly.Error())
	case errors.Is(err, ErrAlreadyCancelled):
		return httpx.Err(http.StatusConflict, "already_cancelled", ErrAlreadyCancelled.Error())
	case errors.Is(err, ErrReasonRequired):
		e := httpx.Err(http.StatusUnprocessableEntity, "invalid", "Give a reason (up to 300 characters)")
		e.Field = "reason"
		return e
	}
	return events.MapError(err)
}

func clientIP(r *http.Request) string {
	if cfg, err := config.LoadCore(); err == nil {
		return httpx.ClientIP(r, cfg.TrustedProxies).String()
	}
	return ""
}

func holder(r *http.Request) (*auth.Principal, *Service, error) {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return nil, nil, err
	}
	s, err := service(r.Context())
	return p, s, err
}

func team(r *http.Request) (events.Actor, *Service, error) {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return events.Actor{}, nil, err
	}
	s, err := service(r.Context())
	if err != nil {
		return events.Actor{}, nil, err
	}
	a := events.Actor{UserID: p.UserID, SuperAdmin: p.State.SuperAdmin, IP: clientIP(r)}
	if !ratelimit.Hit(r.Context(), s.D, ratelimit.Rule{Bucket: "team_ticket_user", Limit: 600, Window: time.Minute}, "user:"+p.UserID.Hex(), time.Now()).Allowed {
		return a, nil, httpx.Err(http.StatusTooManyRequests, "rate_limited", "Too many requests, try again shortly")
	}
	return a, s, nil
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
}

// HandleList: GET /api/tickets (the caller's tickets).
func HandleList(w http.ResponseWriter, r *http.Request) error {
	p, s, err := holder(r)
	if err != nil {
		return err
	}
	vs, err := s.Mine(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"tickets": vs})
	return nil
}

// HandleGet: GET /api/tickets/[ticketNo] (holder only; 404 for anyone else).
func HandleGet(w http.ResponseWriter, r *http.Request) error {
	p, s, err := holder(r)
	if err != nil {
		return err
	}
	v, err := s.Get(r.Context(), p.UserID, r.PathValue("ticketNo"))
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ticket": v})
	return nil
}

// HandleQR: GET /api/tickets/[ticketNo]/qr?size= (PNG; holder only).
func HandleQR(w http.ResponseWriter, r *http.Request) error {
	p, s, err := holder(r)
	if err != nil {
		return err
	}
	t, _, err := s.EntryTicket(r.Context(), p.UserID, r.PathValue("ticketNo"))
	if err != nil {
		return MapError(err)
	}
	size := 512
	if n, err := strconv.Atoi(r.URL.Query().Get("size")); err == nil && n >= 128 && n <= 1024 {
		size = n
	}
	png, err := s.QRPNG(t, size)
	if err != nil {
		return err
	}
	noStore(w)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(png)))
	_, _ = w.Write(png)
	return nil
}

// HandlePDF: GET /api/tickets/[ticketNo]/pdf (holder only).
func HandlePDF(w http.ResponseWriter, r *http.Request) error {
	p, s, err := holder(r)
	if err != nil {
		return err
	}
	t, e, err := s.EntryTicket(r.Context(), p.UserID, r.PathValue("ticketNo"))
	if err != nil {
		return MapError(err)
	}
	org := ""
	if pc, err := config.LoadPayments(); err == nil {
		org = pc.OrgName
	}
	b, err := s.PDF(t, e, org)
	if err != nil {
		return err
	}
	noStore(w)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="ticket-`+t.TicketNo+`.pdf"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
	return nil
}

func eventIDFrom(raw string) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(raw)
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

// HandleCheckin: POST /api/manage/checkin {eventId, code} (any team member). code is a QR
// payload or a typed ticket number. Every scan answers 200 with a result.
func HandleCheckin(w http.ResponseWriter, r *http.Request) error {
	a, s, err := team(r)
	if err != nil {
		return err
	}
	var in struct {
		EventID string `json:"eventId"`
		Code    string `json:"code"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	id, err := eventIDFrom(in.EventID)
	if err != nil {
		return err
	}
	if len(in.Code) > 200 {
		in.Code = in.Code[:200]
	}
	res, err := s.CheckIn(r.Context(), a, id, in.Code)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

// HandleUndo: POST /api/manage/checkin/undo {eventId, ticketNo} (any team member).
func HandleUndo(w http.ResponseWriter, r *http.Request) error {
	a, s, err := team(r)
	if err != nil {
		return err
	}
	var in struct {
		EventID  string `json:"eventId"`
		TicketNo string `json:"ticketNo"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	id, err := eventIDFrom(in.EventID)
	if err != nil {
		return err
	}
	res, err := s.Undo(r.Context(), a, id, in.TicketNo)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

// HandleAttendees: GET /api/manage/events/[id]/attendees?q=&status= (any team member);
// ?only=counts returns just the totals.
func HandleAttendees(w http.ResponseWriter, r *http.Request) error {
	a, s, err := team(r)
	if err != nil {
		return err
	}
	id, err := eventIDFrom(r.PathValue("id"))
	if err != nil {
		return err
	}
	if r.URL.Query().Get("only") == "counts" {
		c, err := s.Counts(r.Context(), a, id)
		if err != nil {
			return MapError(err)
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"counts": c})
		return nil
	}
	list, err := s.Attendees(r.Context(), a, id, r.URL.Query().Get("q"), r.URL.Query().Get("status"))
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, list)
	return nil
}

// HandleVoid: POST /api/manage/events/[id]/tickets/[ticketNo]/cancel {reason} (event admins).
func HandleVoid(w http.ResponseWriter, r *http.Request) error {
	a, s, err := team(r)
	if err != nil {
		return err
	}
	id, err := eventIDFrom(r.PathValue("id"))
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	t, err := s.Void(r.Context(), a, id, r.PathValue("ticketNo"), in.Reason)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ticket": t})
	return nil
}

// HandleTeamPDF: GET /api/manage/events/[id]/tickets/pdf?ticketNo=T…&ticketNo=T… (event
// admins). Without ticketNo it prints every valid ticket (up to MaxPrint).
func HandleTeamPDF(w http.ResponseWriter, r *http.Request) error {
	a, s, err := team(r)
	if err != nil {
		return err
	}
	id, err := eventIDFrom(r.PathValue("id"))
	if err != nil {
		return err
	}
	ts, e, err := s.Printable(r.Context(), a, id, r.URL.Query()["ticketNo"])
	if err != nil {
		return MapError(err)
	}
	org := ""
	if pc, err := config.LoadPayments(); err == nil {
		org = pc.OrgName
	}
	b, err := s.PDFMany(ts, e, org)
	if err != nil {
		return err
	}
	noStore(w)
	name := "tickets-" + e.Slug + ".pdf"
	if len(ts) == 1 {
		name = "ticket-" + ts[0].TicketNo + ".pdf"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
	return nil
}
