package tickets

import (
	qrcode "github.com/skip2/go-qrcode"

	"gonext/internal/events"
	"gonext/internal/orders"
	"gonext/internal/pdf"
)

// QRPNG renders the ticket's QR code as a PNG. Medium error correction keeps the code
// readable on a cracked or dim phone screen.
func (s *Service) QRPNG(t *orders.Ticket, size int) ([]byte, error) {
	return qrcode.Encode(s.QRPayload(t), qrcode.Medium, size)
}

func whereText(e *events.Event) string {
	switch {
	case e.Venue != nil && e.Venue.Address != "":
		return e.Venue.Name + ", " + e.Venue.Address
	case e.Venue != nil:
		return e.Venue.Name
	case e.OnlineURL != nil:
		return "Online (the link is on your ticket page)"
	}
	return ""
}

// PDF renders a one-page A4 ticket. Text outside Latin script prints as "?" (see package pdf).
func (s *Service) PDF(t *orders.Ticket, e *events.Event, orgName string) ([]byte, error) {
	d := pdf.New("Ticket " + t.TicketNo + " - " + e.Title)
	if err := s.addTicketPage(d, t, e, orgName); err != nil {
		return nil, err
	}
	return d.Bytes()
}

// PDFMany renders one page per ticket (the team's printable tickets).
func (s *Service) PDFMany(ts []orders.Ticket, e *events.Event, orgName string) ([]byte, error) {
	d := pdf.New("Tickets - " + e.Title)
	for i := range ts {
		if err := s.addTicketPage(d, &ts[i], e, orgName); err != nil {
			return nil, err
		}
	}
	return d.Bytes()
}

func (s *Service) addTicketPage(d *pdf.Doc, t *orders.Ticket, e *events.Event, orgName string) error {
	q, err := qrcode.New(s.QRPayload(t), qrcode.Medium)
	if err != nil {
		return err
	}
	img := d.AddBitmap(q.Bitmap())
	p := d.AddPage(pdf.A4Width, pdf.A4Height)
	const left, right = 56.0, pdf.A4Width - 56
	width := right - left

	y := pdf.A4Height - 64
	p.Rect(0, pdf.A4Height-8, pdf.A4Width, 8, 0.15)
	label := "TICKET"
	if orgName != "" {
		label = orgName + "  ·  TICKET"
	}
	p.Gray(0.45)
	p.Text(left, y, 9, pdf.Bold, label)
	p.Gray(0)
	y -= 34
	for _, line := range pdf.Wrap(e.Title, width, 24, pdf.Bold) {
		p.Text(left, y, 24, pdf.Bold, line)
		y -= 30
	}
	y -= 4
	p.Text(left, y, 12, pdf.Regular, events.WhenText(e))
	y -= 18
	if w := whereText(e); w != "" {
		for _, line := range pdf.Wrap(w, width, 12, pdf.Regular) {
			p.Text(left, y, 12, pdf.Regular, line)
			y -= 16
		}
	}
	y -= 14
	p.Line(left, y, right, y, 0.75, 0.8)

	// QR code, centred, with the attendee details beside the scanner's view of it.
	const qrSize = 260.0
	y -= 24 + qrSize
	p.Image(img, (pdf.A4Width-qrSize)/2, y, qrSize, qrSize)
	y -= 30
	name := t.AttendeeName
	nw := pdf.TextWidth(name, 18, pdf.Bold)
	p.Text((pdf.A4Width-nw)/2, y, 18, pdf.Bold, name)
	y -= 20
	no := t.TicketNo
	p.Gray(0.35)
	p.Text((pdf.A4Width-pdf.TextWidth(no, 11, pdf.Regular))/2, y, 11, pdf.Regular, no)
	p.Gray(0)

	y -= 40
	p.Line(left, y, right, y, 0.75, 0.8)
	y -= 22
	rows := [][2]string{{"Order", t.OrderNo}, {"Ticket", t.TicketNo}, {"Admits", "One person"}}
	for _, r := range rows {
		p.Gray(0.45)
		p.Text(left, y, 10, pdf.Regular, r[0])
		p.Gray(0)
		p.Text(left+90, y, 10, pdf.Regular, r[1])
		y -= 16
	}
	y -= 12
	p.Gray(0.35)
	for _, line := range pdf.Wrap("Show this QR code at the entrance, on your phone or printed. Each ticket can be scanned once; don't share it.", width, 10, pdf.Regular) {
		p.Text(left, y, 10, pdf.Regular, line)
		y -= 14
	}
	return nil
}
