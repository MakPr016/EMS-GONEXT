package invoices

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/events"
	"gonext/internal/httpx"
	"gonext/internal/logx"
	"gonext/internal/ratelimit"
)

// LimitFile rate-limits document downloads per client IP.
var LimitFile = httpx.Limit(ratelimit.Rule{Bucket: "invoice_file", Limit: 60, Window: time.Minute})

var (
	sharedMu  sync.Mutex
	sharedSvc *Service
)

// Shared returns the process-wide Service (built on first use; failures are retried).
func Shared() (*Service, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedSvc != nil {
		return sharedSvc, nil
	}
	s, err := Default()
	if err != nil {
		return nil, err
	}
	sharedSvc = s
	return s, nil
}

func service(ctx context.Context) (*Service, error) {
	s, err := Shared()
	if err != nil {
		logx.L(ctx).Error("invoices unavailable", "err", err)
		return nil, httpx.Err(http.StatusServiceUnavailable, "invoices_unavailable", "Invoices are not configured")
	}
	return s, nil
}

// MapError converts service errors to API errors.
func MapError(err error) error {
	var ve *ValidationError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound):
		return httpx.ErrNotFound
	case errors.Is(err, ErrPending):
		return httpx.Err(http.StatusConflict, "invoice_pending", ErrPending.Error())
	case errors.Is(err, ErrAdminsOnly):
		return httpx.Err(http.StatusForbidden, "insufficient_role", ErrAdminsOnly.Error())
	case errors.As(err, &ve):
		e := httpx.Err(http.StatusUnprocessableEntity, "invalid", ve.Message)
		e.Field = ve.Field
		return e
	}
	return events.MapError(err)
}

func writePDF(w http.ResponseWriter, name string, b []byte) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.pdf"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

// fileName turns INV/2026-27/000123 into invoice-INV-2026-27-000123.
func fileName(kind string, no *string) string {
	if no == nil {
		return kind
	}
	return kind + "-" + strings.ReplaceAll(*no, "/", "-")
}

func actor(r *http.Request) (events.Actor, error) {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return events.Actor{}, err
	}
	ip := ""
	if cfg, err := config.LoadCore(); err == nil {
		ip = httpx.ClientIP(r, cfg.TrustedProxies).String()
	}
	return events.Actor{UserID: p.UserID, SuperAdmin: p.State.SuperAdmin, IP: ip}, nil
}

// HandleOwnerInvoice: GET /api/orders/[orderNo]/invoice (buyer only; 409 invoice_pending).
func HandleOwnerInvoice(w http.ResponseWriter, r *http.Request) error {
	a, err := actor(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	inv, err := s.OwnerInvoice(r.Context(), a.UserID, r.PathValue("orderNo"))
	if err != nil {
		return MapError(err)
	}
	b, err := InvoicePDF(inv)
	if err != nil {
		return err
	}
	writePDF(w, fileName("invoice", inv.InvoiceNo), b)
	return nil
}

// HandleOwnerReceipt: GET /api/orders/[orderNo]/receipt (buyer only; 409 while unnumbered).
func HandleOwnerReceipt(w http.ResponseWriter, r *http.Request) error {
	a, err := actor(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	rd, err := s.OwnerReceipt(r.Context(), a.UserID, r.PathValue("orderNo"))
	if err != nil {
		return MapError(err)
	}
	b, err := ReceiptPDF(rd.Receipt, rd.Org, rd.Buyer, rd.EventTitle, rd.ReasonText)
	if err != nil {
		return err
	}
	writePDF(w, fileName("receipt", rd.Receipt.ReceiptNo), b)
	return nil
}

// HandleTeamInvoice: GET /api/manage/orders/[orderNo]/invoice (event admins).
func HandleTeamInvoice(w http.ResponseWriter, r *http.Request) error {
	a, err := actor(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	inv, err := s.TeamInvoice(r.Context(), a, r.PathValue("orderNo"))
	if err != nil {
		return MapError(err)
	}
	b, err := InvoicePDF(inv)
	if err != nil {
		return err
	}
	writePDF(w, fileName("invoice", inv.InvoiceNo), b)
	return nil
}

// HandleRegenerate: POST /api/manage/orders/[orderNo]/invoice {reason, buyerName?, buyerAddress?,
// buyerGstin?} (event admins).
func HandleRegenerate(w http.ResponseWriter, r *http.Request) error {
	a, err := actor(r)
	if err != nil {
		return err
	}
	s, err := service(r.Context())
	if err != nil {
		return err
	}
	var in RegenerateInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	inv, err := s.Regenerate(r.Context(), a, r.PathValue("orderNo"), in)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"invoice": map[string]any{"id": inv.ID.Hex(), "status": inv.Status, "fy": inv.FY}})
	return nil
}
