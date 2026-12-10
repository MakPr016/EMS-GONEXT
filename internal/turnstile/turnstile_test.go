package turnstile

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVerify(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.PostForm.Get("response") {
		case "good":
			if r.PostForm.Get("secret") != "s3cret" || r.PostForm.Get("remoteip") != "203.0.113.5" {
				t.Errorf("form %v", r.PostForm)
			}
			_, _ = w.Write([]byte(`{"success":true}`))
		case "down":
			w.WriteHeader(http.StatusBadGateway)
		default:
			_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"]}`))
		}
	}))
	defer srv.Close()
	VerifyURL = srv.URL
	ctx := context.Background()
	if err := Verify(ctx, "", "", ""); err != nil {
		t.Fatalf("disabled: %v", err)
	}
	if err := Verify(ctx, "s3cret", "good", "203.0.113.5"); err != nil {
		t.Fatalf("good: %v", err)
	}
	for _, tok := range []string{"", "bad"} {
		if err := Verify(ctx, "s3cret", tok, ""); !errors.Is(err, ErrFailed) {
			t.Fatalf("token %q: %v", tok, err)
		}
	}
	if err := Verify(ctx, "s3cret", "down", ""); err != nil {
		t.Fatalf("outage must fail open: %v", err)
	}
}
