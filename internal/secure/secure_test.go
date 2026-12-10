package secure

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestSealerRoundTripAndAAD(t *testing.T) {
	s, err := NewSealer(base64.StdEncoding.EncodeToString(RandomBytes(32)))
	if err != nil {
		t.Fatal(err)
	}
	ct := s.Seal([]byte("secret"), []byte("doc-1"))
	pt, err := s.Open(ct, []byte("doc-1"))
	if err != nil || string(pt) != "secret" {
		t.Fatalf("round trip: %q %v", pt, err)
	}
	if _, err := s.Open(ct, []byte("doc-2")); err == nil {
		t.Fatal("open with wrong AAD must fail")
	}
	if _, err := NewSealer("c2hvcnQ="); err == nil {
		t.Fatal("short key must be rejected")
	}
}

func TestRandomCrockford(t *testing.T) {
	v := RandomCrockford(10)
	if len(v) != 10 || strings.ContainsAny(v, "ILOU") {
		t.Fatalf("bad value %q", v)
	}
}

func TestEqual(t *testing.T) {
	if !Equal("abc", "abc") || Equal("abc", "abd") || Equal("abc", "ab") {
		t.Fatal("Equal mismatch")
	}
}
