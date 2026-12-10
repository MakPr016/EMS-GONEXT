package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/events/[slug]/availability
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleAvailability, httpx.LimitPublicRead)(w, r)
}
