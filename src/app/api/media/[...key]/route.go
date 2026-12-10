package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/media/[...key]
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleMedia, httpx.LimitMedia)(w, r)
}
