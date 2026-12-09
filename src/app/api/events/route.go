package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/events
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandlePublicList)(w, r)
}
