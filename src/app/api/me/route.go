package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/privacy"
)

// DELETE /api/me — delete (anonymise) the signed-in account. Needs a recent step-up.
func DELETE(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(privacy.HandleDelete, httpx.MaxBody(1<<10), privacy.Limit)(w, r)
}
