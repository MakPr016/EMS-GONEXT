package httpx

import (
	"mime"
	"net/http"
	"net/url"
)

// simpleTypes are the content types a cross-site form can send without a CORS preflight.
var simpleTypes = map[string]bool{
	"text/plain": true, "multipart/form-data": true, "application/x-www-form-urlencoded": true,
}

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
//     cannot set it without a CORS preflight, which we never grant), or one of extraTypes. Only
//     non-"simple" types may be passed as extraTypes (never text/plain, multipart/form-data or
//     application/x-www-form-urlencoded), so the preflight protection still holds.
func CheckCSRF(r *http.Request, appOrigin string, extraTypes ...string) *APIError {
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
		if err != nil {
			return ErrUnsupportedCT
		}
		if mt == "application/json" {
			return nil
		}
		for _, t := range extraTypes {
			if mt == t && !simpleTypes[t] {
				return nil
			}
		}
		return ErrUnsupportedCT
	}
	return nil
}
