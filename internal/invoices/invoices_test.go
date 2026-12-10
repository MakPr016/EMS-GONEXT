package invoices

import (
	"bytes"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestFYBoundariesInIST(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	cases := map[time.Time]string{
		time.Date(2026, 3, 31, 23, 59, 0, 0, ist): "2025-26",
		time.Date(2026, 4, 1, 0, 1, 0, 0, ist):    "2026-27",
		// 31 March 20:00 UTC is already 1 April 01:30 in India.
		time.Date(2026, 3, 31, 20, 0, 0, 0, time.UTC): "2026-27",
		time.Date(2027, 1, 15, 12, 0, 0, 0, ist):      "2026-27",
		time.Date(2099, 12, 31, 12, 0, 0, 0, ist):     "2099-00",
	}
	for at, want := range cases {
		if got := FY(at); got != want {
			t.Errorf("FY(%s) = %s, want %s", at, got, want)
		}
	}
	if got := FormatNo("INV", "2026-27", 123); got != "INV/2026-27/000123" {
		t.Fatal(got)
	}
}

func TestINR(t *testing.T) {
	for paise, want := range map[int64]string{
		0: "Rs. 0.00", 5: "Rs. 0.05", 49900: "Rs. 499.00", 149999: "Rs. 1,499.99",
		12345678: "Rs. 1,23,456.78", 1000000000: "Rs. 1,00,00,000.00", -2500: "-Rs. 25.00",
	} {
		if got := INR(paise); got != want {
			t.Errorf("INR(%d) = %q, want %q", paise, got, want)
		}
	}
}

func TestDocumentPDFs(t *testing.T) {
	no, fy := "INV/2026-27/000007", "2026-27"
	inv := &Invoice{
		ID: bson.NewObjectID(), InvoiceNo: &no, Status: StatusIssued, FY: &fy, PaidAt: time.Now(), OrderNo: "ORD_X",
		Snapshot: Snapshot{
			Org:   Party{Name: "Test Org", Address: "1 MG Road, Bengaluru", GSTIN: "29ABCDE1234F1Z5"},
			Buyer: Party{Name: "Asha (Rao)", Email: "asha@example.com", Phone: "+919876543210"},
			Event: EventSnap{Title: "Concert", StartsAt: time.Now(), Timezone: "Asia/Kolkata", Venue: "Hall"},
		},
		Lines:  []Line{{Description: "Concert — ticket", Quantity: 2, UnitPaise: 59000, AmountPaise: 118000}},
		Totals: Totals{TotalPaise: 118000, TaxablePaise: 100000, GSTPercent: 18, GSTPaise: 18000, PriceIncludesGST: true},
	}
	b, err := InvoicePDF(inv)
	if err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatalf("invoice pdf: %v", err)
	}
	inv.Status = StatusVoid
	if b, err = InvoicePDF(inv); err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatalf("void invoice pdf: %v", err)
	}
	rno := "RCPT/2026-27/000001"
	ref := "cf_123"
	b, err = ReceiptPDF(&Receipt{ReceiptNo: &rno, PaidAt: time.Now(), OrderNo: "ORD_X", AmountPaise: 49900, PaymentRef: &ref, Reason: "event_cancelled"},
		Party{Name: "Test Org"}, Party{Name: "Asha"}, "Concert", RefundText["event_cancelled"])
	if err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatalf("receipt pdf: %v", err)
	}
}
