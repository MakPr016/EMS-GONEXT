package mail

import (
	"bytes"
	"fmt"
	htmltpl "html/template"
	texttpl "text/template"
)

// Template is a subject (a text template) plus plain-text body; the HTML body is the text wrapped in a minimal,
// escaped layout (with the action link rendered as a button).
type Template struct {
	Subject string
	Text    string
	Action  string // button label; the link is Data["Link"]
}

// Templates by outbox kind. Later phases add order/event kinds.
var Templates = map[string]Template{
	"verify_email": {
		Subject: "Confirm your email",
		Text: `Hi {{.Name}},

Confirm your email address to finish setting up your account:

{{.Link}}

This link expires in 24 hours. If you didn't create an account, you can ignore this email.`,
		Action: "Confirm email",
	},
	"password_reset": {
		Subject: "Reset your password",
		Text: `Hi {{.Name}},

Someone (hopefully you) asked to reset your password. Use this link within 30 minutes:

{{.Link}}

If you didn't ask for this, ignore this email; your password stays the same.`,
		Action: "Reset password",
	},
	"account_claim": {
		Subject: "Set up your account",
		Text: `Hi {{.Name}},

An account was created for you (for example when an organiser issued you a ticket). Set a password to start using it:

{{.Link}}

This link expires in 24 hours.`,
		Action: "Set password",
	},
	"register_attempt": {
		Subject: "Someone tried to sign up with your email",
		Text: `Hi {{.Name}},

Someone tried to create a new account with this email address, but you already have one. If it was you, sign in instead, or reset your password here:

{{.Link}}

If it wasn't you, no action is needed.`,
		Action: "Reset password",
	},
	"event_changed": {
		Subject: "Updated: {{.Title}}",
		Text: `Hi {{.Name}},

The organiser has changed the details of {{.Title}}. It now starts {{.When}}{{if .Where}} at {{.Where}}{{end}}.

{{.Link}}

Your ticket is still valid; there's nothing you need to do.`,
		Action: "View event",
	},
	"order_confirmation": {
		Subject: "Your tickets: {{.Title}}",
		Text: `Hi {{.Name}},

You're going to {{.Title}}. {{.Quantity}} ticket(s), {{.Amount}}. Order {{.OrderNo}}.

When: {{.When}}{{if .Where}}
Where: {{.Where}}{{end}}

Your tickets are on your order page:

{{.Link}}`,
		Action: "View tickets",
	},
	"payment_received_needs_refund": {
		Subject: "We received your payment, but couldn't issue tickets",
		Text: `Hi {{.Name}},

We received {{.Amount}} for order {{.OrderNo}} ({{.Title}}), but couldn't issue tickets because {{.Reason}}.

Your payment has been flagged for a full refund, which the organiser processes. Your order page has a receipt and the latest status:

{{.Link}}`,
		Action: "View order",
	},
	"event_cancelled": {
		Subject: "Cancelled: {{.Title}}",
		Text: `Hi {{.Name}},

{{.Title}}, scheduled for {{.When}}, has been cancelled by the organiser.{{if .Reason}} Their note: {{.Reason}}{{end}}

Your tickets for it are no longer valid. If you paid, your order has been flagged for a refund, which the organiser processes; you'll hear from them if they need anything.

{{.Link}}`,
		Action: "View event",
	},
	"invoice_ready": {
		Subject: "Invoice {{.InvoiceNo}}: {{.Title}}",
		Text: `Hi {{.Name}},

Your invoice {{.InvoiceNo}} for order {{.OrderNo}} ({{.Title}}) is ready. Download it from your order page:

{{.Link}}`,
		Action: "Download invoice",
	},
	"ticket_voided": {
		Subject: "Ticket cancelled: {{.Title}}",
		Text: `Hi {{.Name}},

The organiser of {{.Title}} has cancelled the ticket for {{.Attendee}} ({{.TicketNo}}). It can no longer be used for entry.{{if .Refund}} Your order has been flagged for a refund of this ticket, which the organiser processes.{{end}}

{{.Link}}`,
		Action: "View order",
	},
	"account_deleted": {
		Subject: "Your account has been deleted",
		Text: `Hi {{.Name}},

Your account has been deleted as you asked. We've removed your name, phone number, password and sign-in details, and signed you out everywhere.{{if .Tickets}} {{.Tickets}} upcoming ticket(s) were cancelled.{{end}}{{if .Refunds}} {{.Refunds}} paid order(s) were flagged for a refund, which the organiser processes.{{end}}

We keep paid orders, invoices and receipts because tax law requires it. If you didn't ask for this, reply to this email.`,
	},
}

var layout = htmltpl.Must(htmltpl.New("layout").Parse(`<!doctype html><html><body style="margin:0;background:#fffbf5;font-family:Inter,Arial,sans-serif;color:#262626">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center" style="padding:32px 16px">
<table role="presentation" width="560" cellpadding="0" cellspacing="0" style="background:#ffffff;border:1px solid #f0f0f0;border-radius:8px">
<tr><td style="padding:32px">
{{range .Paragraphs}}<p style="font-size:16px;line-height:1.5;margin:0 0 16px">{{.}}</p>{{end}}
{{if .Link}}<p style="margin:24px 0"><a href="{{.Link}}" style="display:inline-block;background:#ff5e1f;color:#fffbf5;text-decoration:none;padding:12px 24px;border-radius:9999px;font-weight:500">{{.Action}}</a></p>{{end}}
</td></tr></table></td></tr></table></body></html>`))

// Render builds the message for kind with data (Name, Link, …).
func Render(kind, to string, data map[string]any) (Message, error) {
	t, ok := Templates[kind]
	if !ok {
		return Message{}, fmt.Errorf("mail: no template for kind %q", kind)
	}
	tt, err := texttpl.New(kind).Option("missingkey=error").Parse(t.Text)
	if err != nil {
		return Message{}, err
	}
	st, err := texttpl.New(kind + "_subject").Option("missingkey=error").Parse(t.Subject)
	if err != nil {
		return Message{}, err
	}
	var subject bytes.Buffer
	if err := st.Execute(&subject, data); err != nil {
		return Message{}, err
	}
	var text bytes.Buffer
	if err := tt.Execute(&text, data); err != nil {
		return Message{}, err
	}
	// HTML: paragraphs of the text without the bare link line, escaped by html/template.
	var paras []string
	link, _ := data["Link"].(string)
	for _, p := range bytes.Split(text.Bytes(), []byte("\n\n")) {
		s := string(bytes.TrimSpace(p))
		if s == "" || s == link {
			continue
		}
		paras = append(paras, s)
	}
	var html bytes.Buffer
	if err := layout.Execute(&html, map[string]any{"Paragraphs": paras, "Link": link, "Action": t.Action}); err != nil {
		return Message{}, err
	}
	return Message{To: to, Subject: oneLine(subject.String()), Text: text.String(), HTML: html.String()}, nil
}

// oneLine keeps a subject on one line (header injection is also blocked by the providers, but a
// title can legitimately contain odd whitespace).
func oneLine(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		}
		out = append(out, r)
	}
	if len(out) > 150 {
		out = append(out[:147], '…')
	}
	return string(out)
}
