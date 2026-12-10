package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withOrientation inserts an EXIF APP1 segment carrying orientation o after the SOI marker.
func withOrientation(jpg []byte, o uint16) []byte {
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(tiff[18:20], o)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	seg = append(seg, payload...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

func solid(w, h int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}

func decodeDims(t *testing.T, b []byte) (int, int) {
	t.Helper()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || format != "jpeg" {
		t.Fatalf("variant is not a JPEG: %v %s", err, format)
	}
	return cfg.Width, cfg.Height
}

func TestProcessCoverVariants(t *testing.T) {
	src := encodeJPEG(t, solid(2400, 1600, color.RGBA{200, 30, 30, 255}))
	p, err := ProcessCover(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]int{"lg": {1600, 900}, "md": {800, 450}, "og": {1200, 630}}
	if len(p.Variants) != 3 {
		t.Fatalf("variants: %d", len(p.Variants))
	}
	for _, v := range p.Variants {
		w, h := decodeDims(t, v.Data)
		if [2]int{w, h} != want[v.Name] {
			t.Errorf("%s = %dx%d, want %v", v.Name, w, h, want[v.Name])
		}
		if bytes.Contains(v.Data, []byte("Exif")) {
			t.Errorf("%s still carries EXIF", v.Name)
		}
	}
}

func TestProcessCoverAppliesOrientation(t *testing.T) {
	// A 900×1600 portrait stored sideways (1600×900 pixels) with orientation 6 must come out
	// upright, i.e. treated as 900 wide × 1600 tall.
	src := withOrientation(encodeJPEG(t, solid(1600, 900, color.White)), 6)
	if o := jpegOrientation(src); o != 6 {
		t.Fatalf("orientation = %d", o)
	}
	p, err := ProcessCover(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if p.Width != 900 || p.Height != 1600 {
		t.Fatalf("oriented size = %dx%d", p.Width, p.Height)
	}
	// The original EXIF segment must not survive re-encoding.
	for _, v := range p.Variants {
		if jpegOrientation(v.Data) != 1 {
			t.Fatalf("%s kept an orientation tag", v.Name)
		}
	}
}

func TestApplyOrientationMapsPixels(t *testing.T) {
	// 2×1 image: left red, right blue. Rotating 90° clockwise (6) gives 1×2: top red, bottom blue.
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	img.Set(1, 0, color.RGBA{0, 0, 255, 255})
	out := applyOrientation(img, 6)
	if b := out.Bounds(); b.Dx() != 1 || b.Dy() != 2 {
		t.Fatalf("bounds %v", b)
	}
	if r, _, _, _ := out.At(0, 0).RGBA(); r == 0 {
		t.Fatal("top should be red")
	}
	out8 := applyOrientation(img, 8) // counter-clockwise: top blue
	if _, _, b, _ := out8.At(0, 0).RGBA(); b == 0 {
		t.Fatal("top should be blue for orientation 8")
	}
}

func TestProcessCoverRejects(t *testing.T) {
	ctx := context.Background()
	small := encodeJPEG(t, solid(640, 360, color.Black))
	var pngAlpha bytes.Buffer
	_ = png.Encode(&pngAlpha, solid(1000, 600, color.RGBA{0, 0, 0, 0}))
	cases := map[string][]byte{
		"empty":     {},
		"text":      []byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"),
		"too small": small,
		"truncated": small[:200],
		"bomb":      pngHeader(20000, 20000),
		"gif":       []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"),
	}
	for name, data := range cases {
		if _, err := ProcessCover(ctx, data); err == nil {
			t.Errorf("%s: accepted", name)
		} else if _, ok := err.(*InvalidImageError); !ok {
			t.Errorf("%s: want InvalidImageError, got %T %v", name, err, err)
		}
	}
	// Transparent PNGs are accepted and flattened onto white.
	p, err := ProcessCover(ctx, pngAlpha.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, _ := jpeg.Decode(bytes.NewReader(p.Variants[1].Data))
	if r, g, b, _ := img.At(10, 10).RGBA(); r < 0xf000 || g < 0xf000 || b < 0xf000 {
		t.Fatalf("alpha not flattened onto white: %d %d %d", r, g, b)
	}
}

// pngHeader is a PNG whose IHDR claims w×h but has no image data: DecodeConfig succeeds,
// so only the pixel limit can stop it before a huge allocation.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.Write([]byte("\x89PNG\r\n\x1a\n"))
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2
	chunk := func(typ string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(typ)
		b.Write(data)
		crc := crc32.NewIEEE()
		crc.Write([]byte(typ))
		crc.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc.Sum32())
	}
	chunk("IHDR", ihdr)
	chunk("IEND", nil)
	return b.Bytes()
}

func TestKeys(t *testing.T) {
	id := NewID()
	for _, k := range Keys(id) {
		if !KeyPattern.MatchString(k) {
			t.Fatalf("key %q does not match KeyPattern", k)
		}
	}
	for _, bad := range []string{"covers/../etc/passwd", "covers/" + id + "/lg.png", "backups/x", "covers/" + id + "/lg.jpg/.."} {
		if KeyPattern.MatchString(bad) {
			t.Fatalf("KeyPattern accepted %q", bad)
		}
	}
}
