package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// POST /api/manage/events/[id]/cover
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleCoverUpload, events.LimitUpload, events.UploadBody, events.UploadTypes)(w, r)
}

// DELETE /api/manage/events/[id]/cover
func DELETE(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleCoverDelete, events.LimitManageWrite)(w, r)
}
