package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/events/[slug]
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandlePublicGet, httpx.LimitPublicRead)(w, r)
}
