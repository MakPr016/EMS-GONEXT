package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/privacy"
)

// GET /api/me/deletion — what deleting the account would do, and what blocks it.
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(privacy.HandlePreview, privacy.Limit)(w, r)
}
