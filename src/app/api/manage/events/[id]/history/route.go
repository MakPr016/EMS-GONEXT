package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/manage/events/[id]/history
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleHistory)(w, r)
}
