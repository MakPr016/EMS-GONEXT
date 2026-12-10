package httpx

import (
	"encoding/json"
	"fmt"
	"net/http"

	"gonext/internal/logx"
)

// APIError is an error with an HTTP status and a stable machine-readable code.
type APIError struct {
	Status  int
	Code    string
	Message string
	Field   string // optional: the form field the error refers to
	Headers map[string]string
}

func (e *APIError) Error() string { return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message) }

// Err builds an APIError.
func Err(status int, code, msg string) *APIError {
	return &APIError{Status: status, Code: code, Message: msg}
}

// Common errors.
var (
	ErrNotFound       = Err(http.StatusNotFound, "not_found", "Not found")
	ErrUnauthorized   = Err(http.StatusUnauthorized, "unauthorized", "Sign in required")
	ErrBadRequest     = Err(http.StatusBadRequest, "bad_request", "Invalid request")
	ErrInternal       = Err(http.StatusInternalServerError, "internal", "Something went wrong")
	ErrPayloadTooBig  = Err(http.StatusRequestEntityTooLarge, "payload_too_large", "Request body too large")
	ErrCSRF           = Err(http.StatusForbidden, "csrf", "Cross-origin request rejected")
	ErrUnsupportedCT  = Err(http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
	ErrMethodNotAllow = Err(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed")
)

// JSON writes v as a JSON response with the given status.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError writes an error body that always carries the request ID.
func WriteError(w http.ResponseWriter, r *http.Request, e *APIError) {
	for k, v := range e.Headers {
		w.Header().Set(k, v)
	}
	body := map[string]string{
		"code":      e.Code,
		"message":   e.Message,
		"requestId": logx.RequestID(r.Context()),
	}
	if e.Field != "" {
		body["field"] = e.Field
	}
	JSON(w, e.Status, map[string]any{"error": body})
}
