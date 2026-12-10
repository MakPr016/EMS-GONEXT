package cashfree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"gonext/internal/config"
	"gonext/internal/secure"
)

// HTTPClient calls the real Cashfree API (sandbox or production).
type HTTPClient struct {
	BaseURL      string
	ClientID     string
	ClientSecret string
	APIVersion   string
	mode         string
	http         *http.Client
}

// NewHTTPClient builds a client from configuration.
func NewHTTPClient(cfg *config.Payments) *HTTPClient {
	return &HTTPClient{
		BaseURL: cfg.BaseURL(), ClientID: cfg.CashfreeClientID, ClientSecret: cfg.CashfreeClientSecret,
		APIVersion: cfg.CashfreeAPIVersion, mode: cfg.CashfreeMode, http: &http.Client{Timeout: 15 * time.Second},
	}
}

// Mode is "sandbox" or "production".
func (c *HTTPClient) Mode() string { return c.mode }

// idempotencyUUID derives a stable UUID-formatted key from a string, so a retried create for
// the same order is recognised by Cashfree as the same request.
func idempotencyUUID(s string) string {
	h := sha256.Sum256([]byte("gonext:" + s))
	x := hex.EncodeToString(h[:16])
	return x[0:8] + "-" + x[8:12] + "-4" + x[13:16] + "-a" + x[17:20] + "-" + x[20:32]
}

func (c *HTTPClient) do(ctx context.Context, method, path string, body any, idem string, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("x-client-id", c.ClientID)
	req.Header.Set("x-client-secret", c.ClientSecret)
	req.Header.Set("x-api-version", c.APIVersion)
	req.Header.Set("x-request-id", secure.RandomToken(12))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("x-idempotency-key", idempotencyUUID(idem))
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Code    string `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Message == "" {
			e.Message = http.StatusText(res.StatusCode)
		}
		return &APIError{Status: res.StatusCode, Code: e.Code, Type: e.Type, Message: e.Message}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("cashfree: decode %s %s: %w", method, path, err)
		}
	}
	return nil
}

func notFound(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return ErrNotFound
	}
	return err
}

func (c *HTTPClient) CreateOrder(ctx context.Context, r CreateOrderRequest) (*Order, error) {
	r.OrderAmount = Amount(r.AmountPaise)
	var o Order
	if err := c.do(ctx, http.MethodPost, "/orders", r, "create:"+r.OrderID, &o); err != nil {
		return nil, err
	}
	return &o, nil
}

func (c *HTTPClient) GetOrder(ctx context.Context, id string) (*Order, error) {
	var o Order
	if err := c.do(ctx, http.MethodGet, "/orders/"+url.PathEscape(id), nil, "", &o); err != nil {
		return nil, notFound(err)
	}
	return &o, nil
}

func (c *HTTPClient) GetPayments(ctx context.Context, id string) ([]Payment, error) {
	var ps []Payment
	if err := c.do(ctx, http.MethodGet, "/orders/"+url.PathEscape(id)+"/payments", nil, "", &ps); err != nil {
		return nil, notFound(err)
	}
	return ps, nil
}

func (c *HTTPClient) TerminateOrder(ctx context.Context, id string) (*Order, error) {
	var o Order
	if err := c.do(ctx, http.MethodPatch, "/orders/"+url.PathEscape(id), map[string]string{"order_status": OrderTerminated}, "", &o); err != nil {
		return nil, notFound(err)
	}
	return &o, nil
}

func (c *HTTPClient) Recon(ctx context.Context, start, end time.Time, cursor string, limit int) (*ReconPage, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var cur any
	if cursor != "" {
		cur = cursor
	}
	body := map[string]any{
		"pagination": map[string]any{"limit": limit, "cursor": cur},
		"filters":    map[string]any{"start_date": start.UTC().Format(time.RFC3339), "end_date": end.UTC().Format(time.RFC3339)},
	}
	var p ReconPage
	if err := c.do(ctx, http.MethodPost, "/recon", body, "", &p); err != nil {
		return nil, err
	}
	return &p, nil
}
