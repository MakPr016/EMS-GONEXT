package mail

import (
	"strings"
	"testing"
)

func TestRenderEscapesAndIncludesLink(t *testing.T) {
	m, err := Render("verify_email", "a@example.com", map[string]any{
		"Name": `<script>alert(1)</script>`,
		"Link": "https://app.example/verify-email?token=abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Text, "https://app.example/verify-email?token=abc") {
		t.Error("text body must contain the link")
	}
	if strings.Contains(m.HTML, "<script>") {
		t.Error("HTML body must escape user data")
	}
	if !strings.Contains(m.HTML, `href="https://app.example/verify-email?token=abc"`) {
		t.Error("HTML body must contain the button link")
	}
	if _, err := Render("nope", "a@example.com", nil); err == nil {
		t.Error("unknown kind must fail")
	}
	if _, err := Render("verify_email", "a@example.com", map[string]any{"Name": "x"}); err == nil {
		t.Error("missing template data must fail")
	}
}
