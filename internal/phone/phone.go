// Package phone normalises phone numbers to E.164. India (+91) is the default region: a national
// number is 10 digits starting with 6–9. Other country codes are accepted in +<cc><number> form
// with 8–15 digits in total.
package phone

import (
	"errors"
	"strings"
)

// ErrInvalid is returned for numbers that cannot be normalised.
var ErrInvalid = errors.New("enter a valid mobile number, e.g. 98765 43210 or +44 7700 900123")

// Normalize returns the E.164 form of raw, or ErrInvalid.
func Normalize(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	plus := strings.HasPrefix(s, "+")
	var digits strings.Builder
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			digits.WriteRune(c)
		case c == ' ' || c == '-' || c == '(' || c == ')' || c == '.' || (c == '+' && digits.Len() == 0):
		default:
			return "", ErrInvalid
		}
	}
	d := digits.String()
	if plus {
		if strings.HasPrefix(d, "91") {
			return india(d[2:])
		}
		if len(d) < 8 || len(d) > 15 || d[0] == '0' {
			return "", ErrInvalid
		}
		return "+" + d, nil
	}
	switch {
	case len(d) == 10:
		return india(d)
	case len(d) == 11 && d[0] == '0':
		return india(d[1:])
	case len(d) == 12 && strings.HasPrefix(d, "91"):
		return india(d[2:])
	case len(d) == 13 && strings.HasPrefix(d, "091"):
		return india(d[3:])
	}
	return "", ErrInvalid
}

func india(n string) (string, error) {
	if len(n) != 10 || n[0] < '6' || n[0] > '9' {
		return "", ErrInvalid
	}
	return "+91" + n, nil
}
