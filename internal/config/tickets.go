package config

import (
	"os"
	"sync"
)

// Tickets is the ticket QR configuration.
type Tickets struct {
	// QRKeys sign ticket QR codes: the first signs, all verify (rotate by prepending a key;
	// drop the old one once every ticket printed with it is past its event).
	QRKeys []SigningKey
}

var (
	ticketsOnce sync.Once
	tickets     *Tickets
	ticketsErr  error
)

// LoadTickets returns the validated ticket configuration (validated on first use).
func LoadTickets() (*Tickets, error) {
	ticketsOnce.Do(func() { tickets, ticketsErr = parseTickets(os.Getenv) })
	return tickets, ticketsErr
}

func parseTickets(get Getenv) (*Tickets, error) {
	keys, err := ParseKeyList("TICKET_QR_SECRETS", get("TICKET_QR_SECRETS"))
	if err != nil {
		return nil, err
	}
	return &Tickets{QRKeys: keys}, nil
}
