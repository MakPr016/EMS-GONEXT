package httpx

import (
	"mime"
	"net/http"
	"net/url"
)

func isMutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// CheckCSRF enforces the request-level CSRF rules for mutating requests:
//   - Origin must equal the app origin; if Origin is absent, Referer's origin must.
//   - POST/PUT/PATCH must declare Content-Type: application/json (a simple cross-site form post
//     cannot set it without a CORS preflight, which we never grant).
func CheckCSRF(r *http.Request, appOrigin string) *APIError {
	if !isMutating(r.Method) {
		return nil
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		if ref := r.Header.Get("Referer"); ref != "" {
			if u, err := url.Parse(ref); err == nil && u.Scheme != "" && u.Host != "" {
				origin = u.Scheme + "://" + u.Host
			}
		}
	}
	if origin == "" || origin != appOrigin {
		return ErrCSRF
	}
	if r.Method != http.MethodDelete {
		mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mt != "application/json" {
			return ErrUnsupportedCT
		}
	}
	return nil
}
