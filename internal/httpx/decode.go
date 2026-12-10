package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// DecodeJSON decodes a JSON object body into v, rejecting unknown fields and trailing data.
func DecodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return ErrPayloadTooBig
		}
		if errors.Is(err, io.EOF) {
			return Err(http.StatusBadRequest, "bad_request", "Request body is empty")
		}
		return Err(http.StatusBadRequest, "bad_request", "Malformed JSON body")
	}
	if dec.More() {
		return Err(http.StatusBadRequest, "bad_request", "Unexpected data after JSON body")
	}
	return nil
}
