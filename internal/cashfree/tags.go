package cashfree

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// Cashfree order_tags rules, verified against the sandbox on 2026-12-10:
//   - at most 10 tags, each value at most 255 characters;
//   - a value containing a double quote is refused ("order_create_failed: invalid request");
//   - a value containing non-ASCII text (e.g. Devanagari) is refused (order_tags_invalid).
//
// order_note and customer_name accept Unicode, quotes and emoji, so only tags need care.
const (
	MaxTags        = 10
	MaxTagValueLen = 255
)

// ValidateTags reports whether Cashfree would accept tags. The mock gateway enforces it, so
// tests catch a tag the real gateway would refuse.
func ValidateTags(tags map[string]string) error {
	if len(tags) > MaxTags {
		return fmt.Errorf("at most %d order_tags", MaxTags)
	}
	for k, v := range tags {
		if len(v) > MaxTagValueLen {
			return fmt.Errorf("order_tags.%s is longer than %d characters", k, MaxTagValueLen)
		}
		for _, r := range v {
			if r == '"' || r < 0x20 || r > 0x7e {
				return fmt.Errorf("order_tags.%s must be printable ASCII without double quotes", k)
			}
		}
	}
	return nil
}

// EncodeNames packs attendee names into one tag value: base64url (no padding) of their JSON,
// which is plain ASCII whatever script the names are in. Names are dropped from the end until
// the value fits; whoever decodes it pads missing names (recover uses the buyer's name).
func EncodeNames(names []string) string {
	for n := len(names); n >= 0; n-- {
		b, _ := json.Marshal(names[:n])
		if v := base64.RawURLEncoding.EncodeToString(b); len(v) <= MaxTagValueLen {
			return v
		}
	}
	return ""
}

// DecodeNames reverses EncodeNames. It also reads the raw JSON form written before
// schemaV 2. Anything unreadable gives nil.
func DecodeNames(v string) []string {
	var names []string
	if strings.HasPrefix(v, "[") {
		_ = json.Unmarshal([]byte(v), &names)
		return names
	}
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return nil
	}
	_ = json.Unmarshal(b, &names)
	return names
}
