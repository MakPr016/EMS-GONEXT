package stats

import (
	"net/http"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/auth"
	"gonext/internal/db"
	"gonext/internal/events"
	"gonext/internal/httpx"
	"gonext/internal/ratelimit"
)

// Limit rate-limits dashboard reads per client IP.
var Limit = httpx.Limit(ratelimit.Rule{Bucket: "stats", Limit: 240, Window: time.Minute})

func setup(r *http.Request) (*Service, events.Actor, error) {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return nil, events.Actor{}, err
	}
	d, err := db.DB()
	if err != nil {
		return nil, events.Actor{}, err
	}
	es, err := events.Shared()
	if err != nil {
		return nil, events.Actor{}, auth.ErrServiceMisconfigure
	}
	return &Service{D: d, Events: es}, events.Actor{UserID: p.UserID, SuperAdmin: p.State.SuperAdmin}, nil
}

// HandleEvent: GET /api/manage/events/[id]/stats (any team member).
func HandleEvent(w http.ResponseWriter, r *http.Request) error {
	s, a, err := setup(r)
	if err != nil {
		return err
	}
	id, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	st, meta, err := s.EventStats(r.Context(), a, id)
	if err != nil {
		return events.MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"stats": st, "computedAt": meta.ComputedAt, "stale": meta.Stale})
	return nil
}

// HandleOverview: GET /api/manage/stats (the caller's events; all events for a super-admin).
func HandleOverview(w http.ResponseWriter, r *http.Request) error {
	s, a, err := setup(r)
	if err != nil {
		return err
	}
	o, meta, err := s.Overview(r.Context(), a)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"overview": o, "computedAt": meta.ComputedAt, "stale": meta.Stale})
	return nil
}

// HandleRefunds: GET /api/manage/refunds (orders owing money back, on events the caller
// administers).
func HandleRefunds(w http.ResponseWriter, r *http.Request) error {
	s, a, err := setup(r)
	if err != nil {
		return err
	}
	rows, err := s.Refunds(r.Context(), a)
	if err != nil {
		return err
	}
	var total int64
	for _, x := range rows {
		total += x.DuePaise
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"refunds": rows, "totalDuePaise": total})
	return nil
}
