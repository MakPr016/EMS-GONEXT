package pdf

import (
	"bytes"
	"regexp"
	"strconv"
	"testing"
)

func TestDocumentStructure(t *testing.T) {
	d := New("Ticket (test) \\ ₹500")
	img := d.AddBitmap([][]bool{{true, false, true}, {false, true, false}, {true, false, true}})
	p := d.AddPage(A4Width, A4Height)
	p.Text(50, 800, 12, Bold, "Hello (world) – ₹1,499 · आशा")
	p.Line(50, 790, 500, 790, 1, 0.5)
	p.Rect(50, 700, 100, 50, 0.9)
	p.Image(img, 50, 500, 100, 100)
	d.AddPage(A4Width, A4Height).Text(50, 800, 12, Regular, "Page two")
	b, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatal("missing header or trailer")
	}
	// Every xref offset must point at the start of its object.
	m := regexp.MustCompile(`startxref\n(\d+)`).FindSubmatch(b)
	xref, _ := strconv.Atoi(string(m[1]))
	if !bytes.HasPrefix(b[xref:], []byte("xref\n")) {
		t.Fatal("startxref does not point at the xref table")
	}
	entries := regexp.MustCompile(`(\d{10}) 00000 n `).FindAllSubmatch(b[xref:], -1)
	if len(entries) != 10 { // catalog, pages, 2 fonts, info, image, 2×(page, content)
		t.Fatalf("%d objects", len(entries))
	}
	for i, e := range entries {
		off, _ := strconv.Atoi(string(e[1]))
		if want := strconv.Itoa(i+1) + " 0 obj"; !bytes.HasPrefix(b[off:], []byte(want)) {
			t.Fatalf("object %d offset wrong", i+1)
		}
	}
	if !bytes.Contains(b, []byte("/Count 2")) || !bytes.Contains(b, []byte(`/Title (Ticket \(test\) \\ Rs.500)`)) {
		t.Fatal("pages or escaped title missing")
	}
}

func TestEncodeAndWrap(t *testing.T) {
	if got := string(encode("Café – ₹10 आ")); got != "Caf\xe9 \x96 Rs.10 ?" {
		t.Fatalf("encode: %q", got)
	}
	lines := Wrap("The quick brown fox jumps over the lazy dog", 100, 12, Regular)
	if len(lines) < 2 {
		t.Fatalf("wrap: %q", lines)
	}
	for _, l := range lines {
		if TextWidth(l, 12, Regular) > 100 && len(bytes.Fields([]byte(l))) > 1 {
			t.Fatalf("line too wide: %q", l)
		}
	}
}
