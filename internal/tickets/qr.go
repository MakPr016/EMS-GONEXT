// Package tickets serves ticket holders (their tickets, QR codes and PDFs) and the event team
// (check-in, undo, attendee list).
package tickets

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"

	"gonext/internal/config"
)

// QR payload: "GN1.<kid>.<ticketNo>.<sig>", where sig is the first 16 bytes of
// HMAC-SHA256(key[kid], "gonext-ticket-v1|<ticketNo>|<qrSecret>") in unpadded base64url.
//
// The per-ticket qrSecret lives only in the database, so a valid code cannot be made from a
// ticket number alone, and a single ticket's code can be reissued by changing its qrSecret.
// The payload is short (about 45 characters) so the code stays easy to scan from a phone screen.
const qrPrefix = "GN1"

var (
	ticketNoRE = regexp.MustCompile(`^T[0-9A-Z]{12}$`)
	kidRE      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)
)

func qrSig(key []byte, ticketNo, qrSecret string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("gonext-ticket-v1|" + ticketNo + "|" + qrSecret))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

// SignQR returns the QR payload for a ticket, signed with the first (current) key.
func SignQR(keys []config.SigningKey, ticketNo, qrSecret string) string {
	k := keys[0]
	return qrPrefix + "." + k.ID + "." + ticketNo + "." + qrSig(k.Secret, ticketNo, qrSecret)
}

// Scan is a parsed scanner input.
type Scan struct {
	TicketNo string
	kid, sig string
	Manual   bool // typed ticket number, no signature
}

// ParseScan accepts a QR payload or a typed ticket number (case and spaces ignored).
func ParseScan(raw string) (*Scan, bool) {
	raw = strings.TrimSpace(raw)
	if parts := strings.Split(raw, "."); len(parts) == 4 && parts[0] == qrPrefix {
		if !kidRE.MatchString(parts[1]) || !ticketNoRE.MatchString(parts[2]) || len(parts[3]) != 22 {
			return nil, false
		}
		return &Scan{TicketNo: parts[2], kid: parts[1], sig: parts[3]}, true
	}
	no := strings.ToUpper(strings.ReplaceAll(raw, " ", ""))
	if ticketNoRE.MatchString(no) {
		return &Scan{TicketNo: no, Manual: true}, true
	}
	return nil, false
}

// Valid reports whether a QR scan carries a correct signature for the ticket's secret. Every
// configured key verifies, so codes survive a rotation. Manual scans have no signature.
func (s *Scan) Valid(keys []config.SigningKey, qrSecret string) bool {
	if s.Manual {
		return false
	}
	for _, k := range keys {
		if k.ID == s.kid {
			return hmac.Equal([]byte(qrSig(k.Secret, s.TicketNo, qrSecret)), []byte(s.sig))
		}
	}
	return false
}
