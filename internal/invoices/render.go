package invoices

import (
	"strconv"
	"strings"
	"time"

	"gonext/internal/pdf"
)

// INR formats paise as Indian rupees with lakh grouping: 12345678 → "Rs. 1,23,456.78".
// (The standard PDF fonts have no ₹ glyph.)
func INR(paise int64) string {
	neg := paise < 0
	if neg {
		paise = -paise
	}
	whole := strconv.FormatInt(paise/100, 10)
	frac := paise % 100
	var b strings.Builder
	if len(whole) > 3 {
		head, tail := whole[:len(whole)-3], whole[len(whole)-3:]
		var groups []string
		for len(head) > 2 {
			groups = append([]string{head[len(head)-2:]}, groups...)
			head = head[:len(head)-2]
		}
		if head != "" {
			groups = append([]string{head}, groups...)
		}
		whole = strings.Join(groups, ",") + "," + tail
	}
	if neg {
		b.WriteString("-")
	}
	b.WriteString("Rs. " + whole + "." + strconv.FormatInt(frac/10, 10) + strconv.FormatInt(frac%10, 10))
	return b.String()
}

func dateIST(t time.Time) string { return t.In(ist).Format("2 Jan 2006") }

const (
	left  = 56.0
	right = pdf.A4Width - 56
)

type writer struct {
	p *pdf.Page
	y float64
}

func (w *writer) text(x float64, size float64, f pdf.Font, s string) { w.p.Text(x, w.y, size, f, s) }

func (w *writer) rightText(x float64, size float64, f pdf.Font, s string) {
	w.p.Text(x-pdf.TextWidth(s, size, f), w.y, size, f, s)
}

func (w *writer) wrapped(x, width, size float64, f pdf.Font, s string, lead float64) {
	for _, line := range pdf.Wrap(s, width, size, f) {
		w.text(x, size, f, line)
		w.y -= lead
	}
}

func (w *writer) muted(x, size float64, s string) {
	w.p.Gray(0.45)
	w.text(x, size, pdf.Regular, s)
	w.p.Gray(0)
}

func (w *writer) party(x, width float64, label string, p Party) {
	w.muted(x, 8, strings.ToUpper(label))
	w.y -= 14
	w.wrapped(x, width, 11, pdf.Bold, p.Name, 14)
	if p.Address != "" {
		w.wrapped(x, width, 9, pdf.Regular, p.Address, 12)
	}
	for _, s := range []string{p.Email, p.Phone} {
		if s != "" {
			w.text(x, 9, pdf.Regular, s)
			w.y -= 12
		}
	}
	if p.GSTIN != "" {
		w.text(x, 9, pdf.Regular, "GSTIN: "+p.GSTIN)
		w.y -= 12
	}
}

func header(p *pdf.Page, title string, void bool) *writer {
	p.Rect(0, pdf.A4Height-8, pdf.A4Width, 8, 0.15)
	w := &writer{p: p, y: pdf.A4Height - 64}
	w.text(left, 22, pdf.Bold, title)
	if void {
		p.Gray(0.75)
		p.Text(right-pdf.TextWidth("VOID", 40, pdf.Bold), w.y-6, 40, pdf.Bold, "VOID")
		p.Gray(0)
	}
	w.y -= 30
	return w
}

func (w *writer) facts(rows [][2]string) {
	for _, r := range rows {
		if r[1] == "" {
			continue
		}
		w.muted(left, 9, r[0])
		w.text(left+110, 9, pdf.Regular, r[1])
		w.y -= 13
	}
}

// InvoicePDF renders an invoice. A pending invoice never reaches here (409 invoice_pending).
func InvoicePDF(inv *Invoice) ([]byte, error) {
	no := ""
	if inv.InvoiceNo != nil {
		no = *inv.InvoiceNo
	}
	d := pdf.New("Invoice " + no)
	p := d.AddPage(pdf.A4Width, pdf.A4Height)
	title := "Tax Invoice"
	if inv.Snapshot.Org.GSTIN == "" {
		title = "Invoice" // without a GSTIN this is not a tax invoice (docs/ca-review.md)
	}
	w := header(p, title, inv.Status == StatusVoid)
	issued := inv.PaidAt
	if inv.IssuedAt != nil && inv.Replaces != nil {
		issued = *inv.IssuedAt // a reissue is dated when it was reissued
	}
	w.facts([][2]string{{"Invoice number", no}, {"Invoice date", dateIST(issued)}, {"Order", inv.OrderNo},
		{"Payment date", dateIST(inv.PaidAt)}})
	if inv.Replaces != nil && inv.OriginalFY != nil {
		w.facts([][2]string{{"Replaces", "an invoice of FY " + *inv.OriginalFY}})
	}
	if inv.Status == StatusVoid && inv.VoidReason != nil {
		w.facts([][2]string{{"Voided", *inv.VoidReason}})
	}
	w.y -= 14
	top := w.y
	w.party(left, 230, "From", inv.Snapshot.Org)
	fromEnd := w.y
	w.y = top
	w.party(left+260, 230, "Bill to", inv.Snapshot.Buyer)
	if fromEnd < w.y {
		w.y = fromEnd
	}
	w.y -= 18

	// Lines.
	cols := [4]float64{left, right - 230, right - 135, right}
	p.Rect(left, w.y-6, right-left, 20, 0.94)
	w.y += 1
	w.text(cols[0]+6, 9, pdf.Bold, "Description")
	w.rightText(cols[1]+40, 9, pdf.Bold, "Qty")
	w.rightText(cols[2]+40, 9, pdf.Bold, "Unit price")
	w.rightText(cols[3]-6, 9, pdf.Bold, "Amount")
	w.y -= 24
	for _, l := range inv.Lines {
		start := w.y
		w.wrapped(cols[0]+6, cols[1]-cols[0]-20, 10, pdf.Regular, l.Description, 13)
		end := w.y
		w.y = start
		w.rightText(cols[1]+40, 10, pdf.Regular, strconv.Itoa(l.Quantity))
		w.rightText(cols[2]+40, 10, pdf.Regular, INR(l.UnitPaise))
		w.rightText(cols[3]-6, 10, pdf.Regular, INR(l.AmountPaise))
		w.y = end - 4
	}
	ev := inv.Snapshot.Event
	if ev.Title != "" {
		when := ev.StartsAt
		if loc, err := time.LoadLocation(ev.Timezone); err == nil {
			when = when.In(loc)
		}
		w.muted(cols[0]+6, 8, "Event on "+when.Format("Mon, 2 Jan 2006, 3:04 pm MST")+venueSuffix(ev.Venue))
		w.y -= 14
	}
	p.Line(left, w.y, right, w.y, 0.75, 0.8)
	w.y -= 18

	t := inv.Totals
	sum := func(label, value string, f pdf.Font) {
		w.rightText(right-120, 10, f, label)
		w.rightText(right-6, 10, f, value)
		w.y -= 15
	}
	if t.GSTPercent > 0 {
		sum("Taxable value", INR(t.TaxablePaise), pdf.Regular)
		sum("GST @ "+strconv.FormatInt(t.GSTPercent, 10)+"%", INR(t.GSTPaise), pdf.Regular)
	}
	sum("Total", INR(t.TotalPaise), pdf.Bold)
	w.y -= 18
	note := "Amounts are in Indian rupees."
	if t.PriceIncludesGST && t.GSTPercent > 0 {
		note = "Prices include GST. " + note
	}
	w.p.Gray(0.45)
	w.wrapped(left, right-left, 8, pdf.Regular, note+" This invoice was generated electronically and needs no signature.", 11)
	w.p.Gray(0)
	return d.Bytes()
}

func venueSuffix(v string) string {
	if v == "" {
		return ""
	}
	return " at " + v
}

// ReceiptPDF renders a payment receipt for money that will be refunded. Not a tax invoice.
func ReceiptPDF(r *Receipt, org, buyer Party, eventTitle, reasonText string) ([]byte, error) {
	no := ""
	if r.ReceiptNo != nil {
		no = *r.ReceiptNo
	}
	d := pdf.New("Receipt " + no)
	p := d.AddPage(pdf.A4Width, pdf.A4Height)
	w := header(p, "Payment receipt", false)
	w.muted(left, 9, "This is a receipt for money received. It is not a tax invoice.")
	w.y -= 22
	ref := ""
	if r.PaymentRef != nil {
		ref = *r.PaymentRef
	}
	w.facts([][2]string{{"Receipt number", no}, {"Date received", dateIST(r.PaidAt)}, {"Order", r.OrderNo}, {"Payment reference", ref}})
	w.y -= 14
	top := w.y
	w.party(left, 230, "Received by", org)
	end := w.y
	w.y = top
	w.party(left+260, 230, "Received from", buyer)
	if end < w.y {
		w.y = end
	}
	w.y -= 20
	w.muted(left, 9, "AMOUNT RECEIVED")
	w.y -= 22
	w.text(left, 20, pdf.Bold, INR(r.AmountPaise))
	w.y -= 28
	msg := "Payment for " + eventTitle + "."
	if reasonText != "" {
		msg += " No tickets were issued because " + reasonText + "."
	}
	msg += " This amount will be refunded to the original payment method."
	w.wrapped(left, right-left, 11, pdf.Regular, msg, 15)
	return d.Bytes()
}
