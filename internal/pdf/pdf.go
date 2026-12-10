// Package pdf writes simple PDF documents: pages of text in the standard Helvetica fonts,
// lines, filled rectangles and 1-bit images (QR codes). It uses only the standard library:
// the Next Go builder cannot resolve go:embed files inside dependencies, which rules out the
// usual PDF libraries (they embed font metrics).
//
// Known limit: the standard fonts cover Windows-1252 (Latin) only. Text in other scripts
// (Devanagari, Tamil, …) is replaced with "?"; showing it needs an embedded Unicode font with
// shaping, which is out of scope (documented in SECURITY.md under known limits).
package pdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
)

// A4 portrait in points.
const (
	A4Width  = 595.28
	A4Height = 841.89
)

// Doc is a PDF under construction.
type Doc struct {
	pages  []*Page
	images []*image
	Title  string
}

// Page is one page; coordinates are in points from the bottom-left corner.
type Page struct {
	W, H float64
	buf  bytes.Buffer
	imgs map[string]bool
}

type image struct {
	name string
	w, h int
	data []byte // 1 bit per pixel, rows padded to whole bytes, 1 = white
}

// New returns an empty document.
func New(title string) *Doc { return &Doc{Title: title} }

// AddPage appends a page of the given size.
func (d *Doc) AddPage(w, h float64) *Page {
	p := &Page{W: w, H: h, imgs: map[string]bool{}}
	d.pages = append(d.pages, p)
	return p
}

// AddBitmap registers a 1-bit image (true = black) and returns its name for Page.Image.
func (d *Doc) AddBitmap(bits [][]bool) string {
	h := len(bits)
	w := 0
	if h > 0 {
		w = len(bits[0])
	}
	stride := (w + 7) / 8
	data := make([]byte, stride*h)
	for y, row := range bits {
		for x := 0; x < w; x++ {
			if x >= len(row) || !row[x] {
				data[y*stride+x/8] |= 0x80 >> (x % 8) // white
			}
		}
	}
	name := fmt.Sprintf("Im%d", len(d.images)+1)
	d.images = append(d.images, &image{name: name, w: w, h: h, data: data})
	return name
}

// Font selects a standard font.
type Font int

const (
	Regular Font = iota
	Bold
)

// Text draws s with its baseline at (x, y).
func (p *Page) Text(x, y, size float64, f Font, s string) {
	fmt.Fprintf(&p.buf, "BT /F%d %.2f Tf %.2f %.2f Td (%s) Tj ET\n", int(f)+1, size, x, y, escape(encode(s)))
}

// Gray sets the fill colour for following text and rectangles (0 black … 1 white).
func (p *Page) Gray(g float64) { fmt.Fprintf(&p.buf, "%.3f g\n", g) }

// Line draws a line of the given width and grey level.
func (p *Page) Line(x1, y1, x2, y2, width, gray float64) {
	fmt.Fprintf(&p.buf, "q %.3f G %.2f w %.2f %.2f m %.2f %.2f l S Q\n", gray, width, x1, y1, x2, y2)
}

// Rect fills a rectangle with a grey level.
func (p *Page) Rect(x, y, w, h, gray float64) {
	fmt.Fprintf(&p.buf, "q %.3f g %.2f %.2f %.2f %.2f re f Q\n", gray, x, y, w, h)
}

// Image draws a registered image into the box at (x, y) with size w×h.
func (p *Page) Image(name string, x, y, w, h float64) {
	p.imgs[name] = true
	fmt.Fprintf(&p.buf, "q %.2f 0 0 %.2f %.2f %.2f cm /%s Do Q\n", w, h, x, y, name)
}

// TextWidth estimates the width of s in points (Helvetica metrics for common characters).
func TextWidth(s string, size float64, f Font) float64 {
	var units float64
	for _, b := range encode(s) {
		units += charWidth(b, f)
	}
	return units * size / 1000
}

// Wrap splits s into lines no wider than width.
func Wrap(s string, width, size float64, f Font) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		line := ""
		for _, w := range words {
			try := w
			if line != "" {
				try = line + " " + w
			}
			if line != "" && TextWidth(try, size, f) > width {
				lines = append(lines, line)
				line = w
				continue
			}
			line = try
		}
		lines = append(lines, line)
	}
	return lines
}

// Bytes renders the document.
func (d *Doc) Bytes() ([]byte, error) {
	var out bytes.Buffer
	var offsets []int
	obj := func(body string) int {
		offsets = append(offsets, out.Len())
		n := len(offsets)
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", n, body)
		return n
	}
	stream := func(dict string, data []byte) int {
		offsets = append(offsets, out.Len())
		n := len(offsets)
		fmt.Fprintf(&out, "%d 0 obj\n<< %s /Length %d >>\nstream\n", n, dict, len(data))
		out.Write(data)
		out.WriteString("\nendstream\nendobj\n")
		return n
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	// Object numbers are fixed up front: 1 catalog, 2 pages, 3–4 fonts, 5 info, then images,
	// then a (page, content) pair per page.
	nImg := len(d.images)
	firstPage := 6 + nImg
	kids := make([]string, len(d.pages))
	for i := range d.pages {
		kids[i] = fmt.Sprintf("%d 0 R", firstPage+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(d.pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	obj(fmt.Sprintf("<< /Title (%s) /Producer (gonext) >>", escape(encode(d.Title))))
	imgRef := map[string]int{}
	for _, im := range d.images {
		z, err := deflate(im.data)
		if err != nil {
			return nil, err
		}
		imgRef[im.name] = stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 1 /Interpolate false /Filter /FlateDecode", im.w, im.h), z)
	}
	for i, p := range d.pages {
		var xo []string
		for name := range p.imgs {
			xo = append(xo, fmt.Sprintf("/%s %d 0 R", name, imgRef[name]))
		}
		res := "/Font << /F1 3 0 R /F2 4 0 R >>"
		if len(xo) > 0 {
			res += " /XObject << " + strings.Join(xo, " ") + " >>"
		}
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << %s >> /Contents %d 0 R >>", p.W, p.H, res, firstPage+2*i+1))
		z, err := deflate(p.buf.Bytes())
		if err != nil {
			return nil, err
		}
		stream("/Filter /FlateDecode", z)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.Bytes(), nil
}

func deflate(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// cp1252 maps the non-Latin-1 characters of Windows-1252 that text commonly contains.
var cp1252 = map[rune]byte{
	'€': 0x80, '‚': 0x82, '„': 0x84, '…': 0x85, '‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94,
	'•': 0x95, '–': 0x96, '—': 0x97, '™': 0x99,
}

// encode converts text to WinAnsi bytes; characters outside it become "?" (₹ becomes "Rs.").
func encode(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r == '₹':
			out = append(out, "Rs."...)
		case r == '\n' || r == '\r' || r == '\t':
			out = append(out, ' ')
		case r >= 0x20 && r < 0x7f, r >= 0xa0 && r <= 0xff:
			out = append(out, byte(r))
		default:
			if b, ok := cp1252[r]; ok {
				out = append(out, b)
			} else {
				out = append(out, '?')
			}
		}
	}
	return out
}

func escape(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		switch c {
		case '(', ')', '\\':
			sb.WriteByte('\\')
			sb.WriteByte(c)
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// Helvetica widths (per 1000 units) for printable ASCII; others use an average.
var helv = [95]float64{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

var helvBold = [95]float64{
	278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611,
	975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 333, 278, 333, 584, 556,
	333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611,
	611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584,
}

func charWidth(b byte, f Font) float64 {
	if b >= 0x20 && b < 0x7f {
		if f == Bold {
			return helvBold[b-0x20]
		}
		return helv[b-0x20]
	}
	return 556
}
