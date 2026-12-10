package events

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/httpx"
	"gonext/internal/logx"
	"gonext/internal/media"
	"gonext/internal/ratelimit"
)

// Route rate limits (per client IP).
var (
	LimitManageWrite = httpx.Limit(ratelimit.Rule{Bucket: "event_write", Limit: 120, Window: 10 * time.Minute})
	LimitUpload      = httpx.Limit(ratelimit.Rule{Bucket: "media_upload", Limit: 30, Window: time.Hour})
	// UploadBody is the body cap of the cover upload route.
	UploadBody = httpx.MaxBody(media.MaxUploadBytes + 1024)
	// UploadTypes are the raw body types the cover upload accepts.
	UploadTypes = httpx.AcceptTypes("image/jpeg", "image/png", "image/webp")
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

func service() (*Service, error) {
	s, err := Shared()
	if err != nil {
		return nil, auth.ErrServiceMisconfigure
	}
	return s, nil
}

// MapError converts service errors to API errors.
func MapError(err error) error {
	var ve *ValidationError
	var re *RoleError
	var se *StateError
	var ie *media.InvalidImageError
	var ae *httpx.APIError
	field := func(e *httpx.APIError, f string) *httpx.APIError { e.Field = f; return e }
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return ae
	case errors.As(err, &ve):
		return field(httpx.Err(http.StatusUnprocessableEntity, "invalid", ve.Message), ve.Field)
	case errors.As(err, &ie):
		return field(httpx.Err(http.StatusUnprocessableEntity, "invalid_image", ie.Msg), "cover")
	case errors.As(err, &re):
		return field(httpx.Err(http.StatusForbidden, "insufficient_role", "Only the event's admins can change this"), re.Field)
	case errors.As(err, &se):
		return httpx.Err(http.StatusConflict, se.Code, se.Message)
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrNotMember):
		return httpx.ErrNotFound
	case errors.Is(err, ErrInsufficientRole):
		return auth.ErrInsufficientRole
	case errors.Is(err, ErrEventDeleted):
		return httpx.Err(http.StatusConflict, "event_deleted", ErrEventDeleted.Error())
	case errors.Is(err, ErrNotDeleted):
		return httpx.Err(http.StatusConflict, "not_deleted", ErrNotDeleted.Error())
	case errors.Is(err, ErrEventCancelled):
		return httpx.Err(http.StatusConflict, "event_cancelled", ErrEventCancelled.Error())
	case errors.Is(err, ErrVersionConflict):
		return httpx.Err(http.StatusConflict, "version_conflict", ErrVersionConflict.Error())
	case errors.Is(err, ErrCannotCreate):
		return httpx.Err(http.StatusForbidden, "cannot_create", ErrCannotCreate.Error())
	case errors.Is(err, ErrUploadsDisabled):
		return httpx.Err(http.StatusServiceUnavailable, "uploads_disabled", ErrUploadsDisabled.Error())
	case errors.Is(err, ErrUserNotFound):
		return field(httpx.Err(http.StatusUnprocessableEntity, "user_not_found", ErrUserNotFound.Error()), "email")
	case errors.Is(err, ErrAlreadyMember):
		return field(httpx.Err(http.StatusConflict, "already_member", ErrAlreadyMember.Error()), "email")
	case errors.Is(err, ErrLastAdmin):
		return httpx.Err(http.StatusConflict, "last_admin", ErrLastAdmin.Error())
	case errors.Is(err, media.ErrNotPending):
		return httpx.Err(http.StatusConflict, "upload_expired", "The upload expired; try again")
	}
	return err
}

// actor authenticates the caller of a management route.
func actor(r *http.Request) (*Actor, error) {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return nil, err
	}
	ip := ""
	if cfg, err := config.LoadCore(); err == nil {
		ip = httpx.ClientIP(r, cfg.TrustedProxies).String()
	}
	return &Actor{UserID: p.UserID, SuperAdmin: p.State.SuperAdmin, IP: ip}, nil
}

func pathID(r *http.Request, name string) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(r.PathValue(name))
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

// managed authenticates, resolves the service and the [id] path segment.
func managed(r *http.Request) (*Service, *Actor, bson.ObjectID, error) {
	a, err := actor(r)
	if err != nil {
		return nil, nil, bson.ObjectID{}, err
	}
	svc, err := service()
	if err != nil {
		return nil, nil, bson.ObjectID{}, err
	}
	id, err := pathID(r, "id")
	return svc, a, id, err
}

func writeEvent(w http.ResponseWriter, svc *Service, status int, e *Event, role string) {
	httpx.JSON(w, status, map[string]any{"event": Manage(e, role, svc.MediaCfg)})
}

// ---------------------------------------------------------------------------------------------
// Public
// ---------------------------------------------------------------------------------------------

// HandlePublicList: GET /api/events?cursor=
func HandlePublicList(w http.ResponseWriter, r *http.Request) error {
	svc, err := service()
	if err != nil {
		return err
	}
	page, err := svc.ListPublic(r.Context(), r.URL.Query().Get("cursor"), 24)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, page)
	return nil
}

// HandlePublicGet: GET /api/events/[slug]
func HandlePublicGet(w http.ResponseWriter, r *http.Request) error {
	svc, err := service()
	if err != nil {
		return err
	}
	e, err := svc.GetPublic(r.Context(), r.PathValue("slug"))
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"event": Public(e, svc.MediaCfg, true)})
	return nil
}

// HandleAvailability: GET /api/events/[slug]/availability (never cached).
func HandleAvailability(w http.ResponseWriter, r *http.Request) error {
	svc, err := service()
	if err != nil {
		return err
	}
	e, err := svc.GetPublic(r.Context(), r.PathValue("slug"))
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, svc.AvailabilityOf(e))
	return nil
}

// ---------------------------------------------------------------------------------------------
// Management: events
// ---------------------------------------------------------------------------------------------

// HandleManageList: GET /api/manage/events?scope=active|deleted
func HandleManageList(w http.ResponseWriter, r *http.Request) error {
	a, err := actor(r)
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	list, err := svc.ListManaged(r.Context(), *a, r.URL.Query().Get("scope"))
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, list)
	return nil
}

// HandleCreate: POST /api/manage/events
func HandleCreate(w http.ResponseWriter, r *http.Request) error {
	a, err := actor(r)
	if err != nil {
		return err
	}
	var in Input
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	e, err := svc.Create(r.Context(), *a, in)
	if err != nil {
		return MapError(err)
	}
	role := RoleAdmin
	writeEvent(w, svc, http.StatusCreated, e, role)
	return nil
}

// HandleGet: GET /api/manage/events/[id]
func HandleGet(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	e, role, err := svc.Get(r.Context(), *a, id)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

// HandleUpdate: PATCH /api/manage/events/[id]
func HandleUpdate(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	var in Input
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	e, role, err := svc.Update(r.Context(), *a, id, in)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

type reasonBody struct {
	Reason string `json:"reason"`
}

// HandleDelete: DELETE /api/manage/events/[id] {reason}
func HandleDelete(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	var in reasonBody
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	e, role, err := svc.Delete(r.Context(), *a, id, in.Reason)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

// HandlePublish: POST /api/manage/events/[id]/publish
func HandlePublish(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	e, role, err := svc.Publish(r.Context(), *a, id)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

// HandleCancel: POST /api/manage/events/[id]/cancel {reason}
func HandleCancel(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	var in reasonBody
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	e, role, err := svc.Cancel(r.Context(), *a, id, in.Reason)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

// HandleRestore: POST /api/manage/events/[id]/restore (super-admin)
func HandleRestore(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	e, role, err := svc.Restore(r.Context(), *a, id)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

// HandleCoverUpload: POST /api/manage/events/[id]/cover with the raw image as the body
// (Content-Type image/jpeg, image/png or image/webp).
func HandleCoverUpload(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	if !ratelimit.Hit(r.Context(), svc.D, ratelimit.Rule{Bucket: "media_upload_user", Limit: 30, Window: time.Hour},
		"user:"+a.UserID.Hex(), time.Now()).Allowed {
		return httpx.Err(http.StatusTooManyRequests, "rate_limited", "Too many uploads; try again later")
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return httpx.Err(http.StatusRequestEntityTooLarge, "payload_too_large", "Images must be 10 MB or smaller")
		}
		return err
	}
	e, role, err := svc.SetCover(r.Context(), *a, id, data)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

// HandleCoverDelete: DELETE /api/manage/events/[id]/cover
func HandleCoverDelete(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	e, role, err := svc.ClearCover(r.Context(), *a, id)
	if err != nil {
		return MapError(err)
	}
	writeEvent(w, svc, http.StatusOK, e, role)
	return nil
}

// HandleHistory: GET /api/manage/events/[id]/history?before=
func HandleHistory(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	before, _ := strconv.Atoi(r.URL.Query().Get("before"))
	page, err := svc.History(r.Context(), *a, id, before, 50)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, page)
	return nil
}

// HandleRevision: GET /api/manage/events/[id]/history/[version]
func HandleRevision(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	v, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || v < 1 {
		return httpx.ErrNotFound
	}
	rev, err := svc.Revision(r.Context(), *a, id, v)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"revision": rev})
	return nil
}

// HandleJobs: GET /api/manage/events/[id]/jobs
func HandleJobs(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	js, err := svc.Jobs(r.Context(), *a, id)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"jobs": js})
	return nil
}

// ---------------------------------------------------------------------------------------------
// Management: team
// ---------------------------------------------------------------------------------------------

// HandleMembers: GET /api/manage/events/[id]/members
func HandleMembers(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	ms, role, err := svc.Members(r.Context(), *a, id)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"members": ms, "role": role})
	return nil
}

// HandleAddMember: POST /api/manage/events/[id]/members {email, role}
func HandleAddMember(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, err := managed(r)
	if err != nil {
		return err
	}
	var in struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	m, err := svc.AddMember(r.Context(), *a, id, in.Email, in.Role)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"member": m})
	return nil
}

func memberTarget(r *http.Request) (*Service, *Actor, bson.ObjectID, bson.ObjectID, error) {
	svc, a, id, err := managed(r)
	if err != nil {
		return nil, nil, id, id, err
	}
	uid, err := pathID(r, "userId")
	return svc, a, id, uid, err
}

// HandleChangeRole: PATCH /api/manage/events/[id]/members/[userId] {role}
func HandleChangeRole(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, uid, err := memberTarget(r)
	if err != nil {
		return err
	}
	var in struct {
		Role string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	if err := svc.ChangeRole(r.Context(), *a, id, uid, in.Role); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// HandleRemoveMember: DELETE /api/manage/events/[id]/members/[userId]
func HandleRemoveMember(w http.ResponseWriter, r *http.Request) error {
	svc, a, id, uid, err := memberTarget(r)
	if err != nil {
		return err
	}
	if err := svc.RemoveMember(r.Context(), *a, id, uid); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// ---------------------------------------------------------------------------------------------
// Media
// ---------------------------------------------------------------------------------------------

// HandleMedia: GET /api/media/[...key] streams a stored image. Keys are random and objects are
// immutable, so responses are cacheable forever.
func HandleMedia(w http.ResponseWriter, r *http.Request) error {
	key := r.PathValue("key")
	if !media.KeyPattern.MatchString(key) {
		return httpx.ErrNotFound
	}
	st, _, err := media.Shared()
	if err != nil {
		logx.L(r.Context()).Error("media store unavailable", "err", err)
		return httpx.Err(http.StatusServiceUnavailable, "media_unavailable", "Images are unavailable")
	}
	if inm := r.Header.Get("If-None-Match"); inm != "" && inm == `"`+key+`"` {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	obj, err := st.Get(r.Context(), key)
	if errors.Is(err, media.ErrNotFound) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	defer obj.Body.Close()
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Content-Length", strconv.FormatInt(obj.Size, 10))
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("ETag", `"`+key+`"`)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return nil
	}
	_, _ = io.Copy(w, obj.Body)
	return nil
}
