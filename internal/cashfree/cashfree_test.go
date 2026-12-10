package cashfree

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestVerifySignature(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	body := []byte(`{"data":{"payment":{"payment_amount":170.00}},"type":"PAYMENT_SUCCESS_WEBHOOK"}`)
	ms := strconv.FormatInt(now.UnixMilli(), 10)
	sig := Sign("current-secret", ms, body)
	if err := Verify([]string{"current-secret"}, ms, sig, body, now); err != nil {
		t.Fatalf("valid: %v", err)
	}
	// Seconds are accepted too, and the previous secret during rotation.
	sec := strconv.FormatInt(now.Unix(), 10)
	if err := Verify([]string{"new-secret", "current-secret"}, sec, Sign("current-secret", sec, body), body, now); err != nil {
		t.Fatalf("rotation: %v", err)
	}
	cases := map[string]error{
		"wrong secret": Verify([]string{"other"}, ms, sig, body, now),
		"re-encoded":   Verify([]string{"current-secret"}, ms, sig, []byte(strings.Replace(string(body), "170.00", "170", 1)), now),
		"no signature": Verify([]string{"current-secret"}, ms, "", body, now),
		"empty secret": Verify([]string{""}, ms, Sign("", ms, body), body, now),
	}
	for name, err := range cases {
		if !errors.Is(err, ErrSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := Verify([]string{"current-secret"}, ms, sig, body, now.Add(6*time.Minute)); !errors.Is(err, ErrStale) {
		t.Errorf("stale: %v", err)
	}
	if err := Verify([]string{"current-secret"}, "yesterday", sig, body, now); !errors.Is(err, ErrStale) {
		t.Errorf("garbage timestamp: %v", err)
	}
}

func TestAmountsAndHelpers(t *testing.T) {
	for paise, want := range map[int64]string{0: "0.00", 5: "0.05", 49900: "499.00", 49950: "499.50", 100000000: "1000000.00"} {
		if got := string(Amount(paise)); got != want {
			t.Errorf("Amount(%d) = %s", paise, got)
		}
	}
	if Paise(499.5) != 49950 || Paise(0.29) != 29 || Paise(1.005) != 101 && Paise(1.005) != 100 {
		t.Error("Paise rounding")
	}
	var f struct {
		A FlexString `json:"a"`
		B FlexString `json:"b"`
	}
	_ = json.Unmarshal([]byte(`{"a":12345678901,"b":"x9"}`), &f)
	if f.A != "12345678901" || f.B != "x9" {
		t.Errorf("FlexString: %+v", f)
	}
	if got := Truncate(strings.Repeat("é", 200), 255); len(got) > 255 || !strings.HasPrefix(got, "é") || len(got)%2 != 0 {
		t.Errorf("Truncate split a rune: %d bytes", len(got))
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-a[0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(idempotencyUUID("create:ORD_X")) {
		t.Error("idempotency key is not UUID-shaped")
	}
	if idempotencyUUID("a") != idempotencyUUID("a") || idempotencyUUID("a") == idempotencyUUID("b") {
		t.Error("idempotency key not stable")
	}
}

func TestRedact(t *testing.T) {
	raw := []byte(`{"data":{"customer_details":{"customer_email":"a@b.c","customer_phone":"9999999999","customer_id":"u1"},
		"payment":{"payment_method":{"upi":{"upi_id":"me@okbank"}},"payment_amount":10}}}`)
	b, _ := json.Marshal(Redact(raw))
	s := string(b)
	if strings.Contains(s, "a@b.c") || strings.Contains(s, "9999999999") || strings.Contains(s, "me@okbank") || !strings.Contains(s, `"customer_id":"u1"`) {
		t.Fatalf("redacted: %s", s)
	}
}

func TestHTTPClient(t *testing.T) {
	var gotHeaders http.Header
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/pg/orders":
			_, _ = w.Write([]byte(`{"cf_order_id":2149460581,"order_id":"ORD_1","order_amount":499,"order_currency":"INR","order_status":"ACTIVE","payment_session_id":"sess_1","order_expiry_time":"2026-12-10T10:15:00+05:30"}`))
		case r.URL.Path == "/pg/orders/missing":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"order not found","code":"order_not_found","type":"invalid_request_error"}`))
		case r.URL.Path == "/pg/orders/ORD_1/payments":
			_, _ = w.Write([]byte(`[{"cf_payment_id":"91","order_id":"ORD_1","payment_status":"SUCCESS","payment_amount":499.00,"payment_currency":"INR"}]`))
		case r.Method == http.MethodPatch:
			_, _ = w.Write([]byte(`{"order_id":"ORD_1","order_status":"TERMINATION_REQUESTED"}`))
		default:
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"message":"boom","type":"api_error"}`))
		}
	}))
	defer srv.Close()
	c := &HTTPClient{BaseURL: srv.URL + "/pg", ClientID: "id", ClientSecret: "sec", APIVersion: "2025-01-01", http: srv.Client()}
	ctx := context.Background()
	o, err := c.CreateOrder(ctx, CreateOrderRequest{OrderID: "ORD_1", AmountPaise: 49900, OrderCurrency: "INR",
		Customer: Customer{CustomerID: "u", CustomerPhone: "9999999999"}})
	if err != nil || o.CFOrderID != "2149460581" || o.PaymentSessionID != "sess_1" {
		t.Fatalf("create: %+v %v", o, err)
	}
	if gotHeaders.Get("x-client-id") != "id" || gotHeaders.Get("x-api-version") != "2025-01-01" || gotHeaders.Get("x-idempotency-key") == "" {
		t.Fatalf("headers: %v", gotHeaders)
	}
	if gotBody["order_amount"] != 499.0 {
		t.Fatalf("order_amount sent as %v", gotBody["order_amount"])
	}
	if _, err := c.GetOrder(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	ps, err := c.GetPayments(ctx, "ORD_1")
	if err != nil || len(ps) != 1 || Paise(ps[0].PaymentAmount) != 49900 {
		t.Fatalf("payments: %+v %v", ps, err)
	}
	if o, err := c.TerminateOrder(ctx, "ORD_1"); err != nil || o.OrderStatus != OrderTerminationRequested || gotBody["order_status"] != "TERMINATED" {
		t.Fatalf("terminate: %+v %v", o, err)
	}
	_, err = c.GetOrder(ctx, "explode")
	if err == nil || Definitive(err) {
		t.Fatalf("5xx must be ambiguous: %v", err)
	}
	if !Definitive(&APIError{Status: 400}) || Definitive(&APIError{Status: 429}) || Definitive(errors.New("timeout")) {
		t.Fatal("Definitive classification")
	}
}

func TestTagsSafeForCashfree(t *testing.T) {
	names := []string{"आशा शर्मा", `O"Brien`, "Ravi 🎉"}
	v := EncodeNames(names)
	if err := ValidateTags(map[string]string{"attendeeNames": v}); err != nil {
		t.Fatalf("encoded names refused: %v", err)
	}
	if got := DecodeNames(v); strings.Join(got, "|") != strings.Join(names, "|") {
		t.Fatalf("round trip: %q", got)
	}
	if got := DecodeNames(`["Asha","Ravi"]`); len(got) != 2 || got[1] != "Ravi" {
		t.Fatalf("legacy JSON form: %q", got)
	}
	long := make([]string, 10)
	for i := range long {
		long[i] = strings.Repeat("नाम", 20)
	}
	v = EncodeNames(long)
	got := DecodeNames(v)
	if len(v) > MaxTagValueLen || len(got) == 0 || len(got) >= 10 || got[0] != long[0] {
		t.Fatalf("truncation: len %d, %d names", len(v), len(got))
	}
	for _, bad := range []string{`say "hi"`, "आशा", "line\nbreak", strings.Repeat("a", 256)} {
		if ValidateTags(map[string]string{"k": bad}) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	many := map[string]string{}
	for i := 0; i < 11; i++ {
		many[strconv.Itoa(i)] = "x"
	}
	if ValidateTags(many) == nil {
		t.Fatal("accepted 11 tags")
	}
}
