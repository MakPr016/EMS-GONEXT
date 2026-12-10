package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/manage/events/[id]/history/[version]
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleRevision, httpx.LimitManageRead)(w, r)
}
