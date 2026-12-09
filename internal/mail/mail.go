// Package mail sends email through a pluggable provider: console (development), resend (HTTPS
// API) or smtp (any SMTP relay, including Amazon SES's SMTP interface).
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"gonext/internal/config"
	"gonext/internal/logx"
	"gonext/internal/secure"
)

// Message is a rendered email.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// Provider delivers messages.
type Provider interface {
	Send(ctx context.Context, from string, m Message) error
}

// FromConfig builds the configured provider.
func FromConfig(a *config.Auth) Provider {
	switch a.MailProvider {
	case "resend":
		return &Resend{APIKey: a.MailAPIKey}
	case "smtp":
		return &SMTP{Addr: a.SMTPAddr, User: a.SMTPUser, Pass: a.SMTPPass}
	default:
		return Console{}
	}
}

// Console logs messages (development only; refused in production by config).
type Console struct{}

// Send implements Provider.
func (Console) Send(ctx context.Context, from string, m Message) error {
	logx.L(ctx).Info("email (console provider)", "to", m.To, "subject", m.Subject, "text", m.Text)
	return nil
}

// Memory records messages (tests).
type Memory struct {
	mu   sync.Mutex
	Sent []Message
	Fail error
}

// Send implements Provider.
func (p *Memory) Send(_ context.Context, _ string, m Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Fail != nil {
		return p.Fail
	}
	p.Sent = append(p.Sent, m)
	return nil
}

// Messages returns a copy of what was sent.
func (p *Memory) Messages() []Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Message(nil), p.Sent...)
}

// Resend sends through https://api.resend.com.
type Resend struct {
	APIKey   string
	Endpoint string // tests
	Client   *http.Client
}

// Send implements Provider.
func (p *Resend) Send(ctx context.Context, from string, m Message) error {
	endpoint := p.Endpoint
	if endpoint == "" {
		endpoint = "https://api.resend.com/emails"
	}
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	body, _ := json.Marshal(map[string]any{
		"from": from, "to": []string{m.To}, "subject": m.Subject, "text": m.Text, "html": m.HTML,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("resend: %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return nil
}

// SMTP sends through an SMTP relay with STARTTLS (required unless the host is loopback).
type SMTP struct {
	Addr, User, Pass string
}

// Send implements Provider.
func (p *SMTP) Send(ctx context.Context, from string, m Message) error {
	host, _, err := net.SplitHostPort(p.Addr)
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", p.Addr)
	if err != nil {
		return err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	} else if host != "localhost" && host != "127.0.0.1" {
		return errors.New("smtp: server does not offer STARTTLS")
	}
	if p.User != "" {
		if err := c.Auth(smtp.PlainAuth("", p.User, p.Pass, host)); err != nil {
			return err
		}
	}
	addr := func(s string) string {
		if i := strings.LastIndex(s, "<"); i >= 0 {
			return strings.TrimSuffix(s[i+1:], ">")
		}
		return s
	}
	if err := c.Mail(addr(from)); err != nil {
		return err
	}
	if err := c.Rcpt(m.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(buildMIME(from, m)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func buildMIME(from string, m Message) []byte {
	boundary := "b-" + secure.RandomToken(12)
	var b bytes.Buffer
	hdr := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	hdr("From", from)
	hdr("To", m.To)
	hdr("Subject", m.Subject)
	hdr("MIME-Version", "1.0")
	hdr("Date", time.Now().UTC().Format(time.RFC1123Z))
	hdr("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	b.WriteString("\r\n")
	part := func(ct, body string) {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", boundary, ct)
		qp := quotedprintable.NewWriter(&b)
		_, _ = qp.Write([]byte(body))
		_ = qp.Close()
		b.WriteString("\r\n")
	}
	part("text/plain", m.Text)
	if m.HTML != "" {
		part("text/html", m.HTML)
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes()
}
