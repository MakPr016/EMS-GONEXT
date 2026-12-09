package events

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // IANA zones on hosts without a zoneinfo database (Windows, distroless)
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"gonext/internal/secure"
)

// ValidationError carries a field-level message (422).
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &ValidationError{Field: field, Message: msg} }

// Opt is an optional JSON field that distinguishes "absent" from "null".
type Opt[T any] struct {
	Set  bool // present in the body (possibly null)
	Null bool
	V    T
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *Opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.V)
}

// VenueInput is the venue as sent by the editor.
type VenueInput struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	MapURL  string `json:"mapUrl"`
}

// Input is the body of create (POST) and update (PATCH). Times are wall-clock values
// ("2026-12-20T18:30") in the event's timezone.
type Input struct {
	Version       int             `json:"version"` // PATCH: the version being edited
	Title         Opt[string]     `json:"title"`
	Summary       Opt[string]     `json:"summary"`
	DescriptionMd Opt[string]     `json:"descriptionMd"`
	Venue         Opt[VenueInput] `json:"venue"`
	OnlineURL     Opt[string]     `json:"onlineUrl"`
	StartsAt      Opt[string]     `json:"startsAt"`
	EndsAt        Opt[string]     `json:"endsAt"`
	Timezone      Opt[string]     `json:"timezone"`
	PricePaise    Opt[int64]      `json:"pricePaise"`
	Capacity      Opt[int]        `json:"capacity"`
	MaxPerOrder   Opt[int]        `json:"maxPerOrder"`
	MaxPerUser    Opt[int]        `json:"maxPerUser"`
	RegOpensAt    Opt[string]     `json:"regOpensAt"`
	RegClosesAt   Opt[string]     `json:"regClosesAt"`
	Slug          Opt[string]     `json:"slug"`
}

// cleanLine collapses whitespace and strips control characters from single-line text.
func cleanLine(s string) string {
	s = norm.NFC.String(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// cleanText normalises multi-line text (Markdown): NFC, CRLF → LF, no control characters other
// than newline and tab, trailing whitespace trimmed.
func cleanText(s string) string {
	s = norm.NFC.String(strings.ReplaceAll(s, "\r\n", "\n"))
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimRight(s, " \n\t")
}

func checkLen(field, s string, max int, required bool) error {
	if required && s == "" {
		return invalid(field, "This field is required")
	}
	if utf8.RuneCountInString(s) > max {
		return invalid(field, "Too long (at most "+itoa(max)+" characters)")
	}
	return nil
}

func itoa(n int) string { return strconv.Itoa(n) }

// CleanURL validates a user-supplied link: https only, at most 2 KB, with a host and no
// credentials. Returns the normalised form.
func CleanURL(field, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > MaxURL {
		return "", invalid(field, "Link is too long")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", invalid(field, "Enter a full https:// link")
	}
	if strings.ContainsAny(u.Host, " <>\"'") {
		return "", invalid(field, "Enter a full https:// link")
	}
	return u.String(), nil
}

// SlugPattern is the slug format (also the revalidate tag format: event:<slug>).
var SlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,98}[a-z0-9]$`)

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify derives a slug base from a title (ASCII letters and digits only).
func Slugify(title string) string {
	s := norm.NFKD.String(strings.ToLower(title))
	var b strings.Builder
	for _, r := range s {
		if r < 128 {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(nonSlug.ReplaceAllString(b.String(), "-"), "-")
	if len(out) > 80 {
		out = strings.Trim(out[:80], "-")
	}
	return out
}

// NewSlug returns "<base>-<5 random chars>" (or just the random part for titles without ASCII).
func NewSlug(title string) string {
	suffix := strings.ToLower(secure.RandomCrockford(5))
	if base := Slugify(title); base != "" {
		return base + "-" + suffix
	}
	return "event-" + suffix
}

// LoadZone validates an IANA timezone name.
func LoadZone(field, name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 || strings.EqualFold(name, "local") {
		return nil, invalid(field, "Choose a timezone")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, invalid(field, "Unknown timezone")
	}
	return loc, nil
}

// ParseLocal reads a wall-clock time ("2026-12-20T18:30", seconds optional) in loc.
func ParseLocal(field, raw string, loc *time.Location) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{LocalLayout, "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			if t.Year() < 2000 || t.Year() > 2200 {
				return time.Time{}, invalid(field, "Enter a realistic date")
			}
			return t.UTC().Truncate(time.Minute), nil
		}
	}
	return time.Time{}, invalid(field, "Enter a date and time")
}
