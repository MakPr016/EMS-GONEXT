package phone

import "testing"

func TestNormalize(t *testing.T) {
	ok := map[string]string{
		"9876543210":        "+919876543210",
		"98765 43210":       "+919876543210",
		"098765-43210":      "+919876543210",
		"+91 98765 43210":   "+919876543210",
		"919876543210":      "+919876543210",
		"0919876543210":     "+919876543210",
		"6000000000":        "+916000000000",
		"+44 7700 900123":   "+447700900123",
		"+1 (415) 555-2671": "+14155552671",
	}
	for in, want := range ok {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "12345", "5876543210", "+91 5876543210", "+0123456789", "98765x43210", "+1234567", "+1234567890123456", "+91 98765 4321"} {
		if got, err := Normalize(bad); err == nil {
			t.Errorf("Normalize(%q) = %q, want error", bad, got)
		}
	}
}
