package password

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	cases := map[string]error{
		"short1":                ErrTooShort,
		"Password123":           ErrCommon, // case-insensitive
		"correct horse battery": nil,
		strings.Repeat("a", 72): nil,
		strings.Repeat("a", 73): ErrTooLong,
		strings.Repeat("é", 37): ErrTooLong, // 74 bytes, 37 runes
		"Grüße-aus-Köln-2026!":  nil,
	}
	for pw, want := range cases {
		if got := Validate(pw); got != want {
			t.Errorf("Validate(%q) = %v, want %v", pw, got, want)
		}
	}
}

func TestHashCheck(t *testing.T) {
	h, err := Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !Check(h, "correct horse battery") || Check(h, "correct horse batterz") || Check("", "x") {
		t.Fatal("hash/check mismatch")
	}
}
