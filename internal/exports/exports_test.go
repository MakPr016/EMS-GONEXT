package exports

import "testing"

func TestSafeCell(t *testing.T) {
	for in, want := range map[string]string{
		"":                        "",
		"Asha":                    "Asha",
		"=HYPERLINK(\"x\",\"y\")": "'=HYPERLINK(\"x\",\"y\")",
		"+91 98765":               "'+91 98765",
		"-2":                      "'-2",
		"@SUM(A1)":                "'@SUM(A1)",
		"\tcmd":                   "'\tcmd",
		"a=b":                     "a=b",
	} {
		if got := SafeCell(in); got != want {
			t.Errorf("SafeCell(%q) = %q, want %q", in, got, want)
		}
	}
	if rupees(int64(149999)) != "1499.99" || rupees(int64(5)) != "0.05" || rupees("x") != "" {
		t.Fatal("rupees")
	}
}
