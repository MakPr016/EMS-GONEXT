package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // decoder registration
	"net/http"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // decoder registration
)

// Upload limits for cover images.
const (
	MaxUploadBytes = 10 << 20 // 10 MB
	MaxPixels      = 30_000_000
	MaxSide        = 12_000
	MinWidth       = 800
	MinHeight      = 450
	jpegQuality    = 82
)

// AllowedTypes are the accepted upload formats (checked against the sniffed content, not the
// declared type or file name).
var AllowedTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true}

// Variant is one rendered size.
type Variant struct {
	Name          string // lg | md | og
	Width, Height int
	Upscale       bool // og must be exactly this size for link previews
}

// CoverVariants: a 16:9 banner in two sizes and a 1200×630 social preview.
var CoverVariants = []Variant{
	{Name: "lg", Width: 1600, Height: 900},
	{Name: "md", Width: 800, Height: 450},
	{Name: "og", Width: 1200, Height: 630, Upscale: true},
}

// Rendered is one encoded variant.
type Rendered struct {
	Name string
	Data []byte
}

// Processed is the result of processing an upload.
type Processed struct {
	SourceType    string
	Width, Height int // source dimensions after orientation
	Variants      []Rendered
}

// InvalidImageError is a user-facing validation failure.
type InvalidImageError struct{ Msg string }

func (e *InvalidImageError) Error() string { return e.Msg }

func invalidImage(msg string) error { return &InvalidImageError{Msg: msg} }

// sem bounds concurrent decodes per process: a 30 MP image needs ~120 MB as RGBA.
var sem = make(chan struct{}, 2)

// ProcessCover validates an uploaded image and renders the cover variants as baseline JPEGs.
// Re-encoding drops every byte of the original file other than pixels: EXIF (including GPS),
// ICC profiles, comments and anything appended to the file. JPEG EXIF orientation is applied
// first so phone photos are upright.
func ProcessCover(ctx context.Context, data []byte) (*Processed, error) {
	if len(data) == 0 {
		return nil, invalidImage("The file is empty")
	}
	if len(data) > MaxUploadBytes {
		return nil, invalidImage("Images must be 10 MB or smaller")
	}
	ct := http.DetectContentType(data)
	if !AllowedTypes[ct] {
		return nil, invalidImage("Upload a JPEG, PNG or WebP image")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || "image/"+format != ct {
		return nil, invalidImage("The image could not be read")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxSide || cfg.Height > MaxSide || cfg.Width*cfg.Height > MaxPixels {
		return nil, invalidImage("The image is too large (at most 30 megapixels and 12000 px per side)")
	}

	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, invalidImage("The image could not be read")
	}
	if ct == "image/jpeg" {
		img = applyOrientation(img, jpegOrientation(data))
	}
	b := img.Bounds()
	if b.Dx() < MinWidth || b.Dy() < MinHeight {
		return nil, invalidImage("Use an image at least 800 × 450 pixels (1600 × 900 or larger looks best)")
	}

	out := &Processed{SourceType: ct, Width: b.Dx(), Height: b.Dy()}
	for _, v := range CoverVariants {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		enc, err := render(img, v)
		if err != nil {
			return nil, err
		}
		out.Variants = append(out.Variants, Rendered{Name: v.Name, Data: enc})
	}
	return out, nil
}

// render crops the centre of src to the variant's aspect ratio, scales it and encodes a JPEG
// flattened onto white (JPEG has no alpha).
func render(src image.Image, v Variant) ([]byte, error) {
	b := src.Bounds()
	crop := centerCrop(b, v.Width, v.Height)
	w, h := v.Width, v.Height
	if !v.Upscale && crop.Dx() < w {
		w = crop.Dx()
		h = w * v.Height / v.Width
	}
	var from image.Image = src
	fromRect := crop
	// Two-step downscale for very large sources: a cheap bilinear pass to ~2× the target, then
	// Catmull-Rom for the final size.
	if crop.Dx() > 4*w {
		mid := image.NewRGBA(image.Rect(0, 0, 2*w, 2*h))
		draw.BiLinear.Scale(mid, mid.Bounds(), src, crop, draw.Src, nil)
		from, fromRect = mid, mid.Bounds()
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), from, fromRect, draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// centerCrop returns the largest centred rectangle of b with aspect w:h.
func centerCrop(b image.Rectangle, w, h int) image.Rectangle {
	bw, bh := b.Dx(), b.Dy()
	cw, ch := bw, bw*h/w
	if ch > bh {
		ch = bh
		cw = bh * w / h
	}
	x0 := b.Min.X + (bw-cw)/2
	y0 := b.Min.Y + (bh-ch)/2
	return image.Rect(x0, y0, x0+cw, y0+ch)
}

// jpegOrientation reads the EXIF orientation tag (1–8) of a JPEG; 1 when absent or unreadable.
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return 1
		}
		marker := data[i+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan / end of image
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(data) {
			return 1
		}
		seg := data[i+4 : i+2+segLen]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			if o, err := tiffOrientation(seg[6:]); err == nil {
				return o
			}
			return 1
		}
		i += 2 + segLen
	}
	return 1
}

func tiffOrientation(t []byte) (int, error) {
	if len(t) < 8 {
		return 0, errors.New("short tiff")
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 0, errors.New("bad byte order")
	}
	if bo.Uint16(t[2:4]) != 42 {
		return 0, errors.New("bad tiff magic")
	}
	off := int(bo.Uint32(t[4:8]))
	if off < 8 || off+2 > len(t) {
		return 0, errors.New("bad ifd offset")
	}
	n := int(bo.Uint16(t[off : off+2]))
	for k := 0; k < n; k++ {
		e := off + 2 + 12*k
		if e+12 > len(t) {
			break
		}
		if bo.Uint16(t[e:e+2]) == 0x0112 {
			v := int(bo.Uint16(t[e+8 : e+10]))
			if v >= 1 && v <= 8 {
				return v, nil
			}
			return 0, errors.New("bad orientation")
		}
	}
	return 1, nil
}

// applyOrientation transforms img so it displays upright for EXIF orientation o.
func applyOrientation(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	W, H := b.Dx(), b.Dy()
	src := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	dw, dh := W, H
	if o >= 5 {
		dw, dh = H, W
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = W-1-x, y
			case 3:
				sx, sy = W-1-x, H-1-y
			case 4:
				sx, sy = x, H-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, H-1-x
			case 7:
				sx, sy = W-1-y, H-1-x
			case 8:
				sx, sy = W-1-y, x
			}
			si := src.PixOffset(sx, sy)
			di := dst.PixOffset(x, y)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}
