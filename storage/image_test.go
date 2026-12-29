package storage

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

// The upright test picture, 64 wide and 32 high, has one colour in each
// quarter.
var (
	red   = color.RGBA{220, 30, 30, 255}
	green = color.RGBA{30, 200, 30, 255}
	blue  = color.RGBA{30, 30, 220, 255}
	white = color.RGBA{240, 240, 240, 255}
)

const visualW, visualH = 64, 32

// visual returns the colour of the upright picture at x, y.
func visual(x, y int) color.RGBA {
	left, top := x < visualW/2, y < visualH/2
	switch {
	case top && left:
		return red
	case top:
		return green
	case left:
		return blue
	}
	return white
}

// stored builds the pixels a camera would save for EXIF orientation o. The
// EXIF standard defines an orientation by where the saved picture's first
// row and first column sit in the upright picture:
//
//	1 top, left      2 top, right     3 bottom, right  4 bottom, left
//	5 left, top      6 right, top     7 right, bottom  8 left, bottom
func stored(o int) *image.RGBA {
	w, h := visualW, visualH
	if o >= 5 {
		w, h = visualH, visualW
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for r := 0; r < h; r++ {
		for c := 0; c < w; c++ {
			var x, y int
			switch o {
			case 1:
				x, y = c, r
			case 2:
				x, y = visualW-1-c, r
			case 3:
				x, y = visualW-1-c, visualH-1-r
			case 4:
				x, y = c, visualH-1-r
			case 5:
				x, y = r, c
			case 6:
				x, y = visualW-1-r, c
			case 7:
				x, y = visualW-1-r, visualH-1-c
			case 8:
				x, y = r, visualH-1-c
			}
			img.SetRGBA(c, r, visual(x, y))
		}
	}
	return img
}

// jpegWithOrientation encodes img as a JPEG carrying an EXIF block that
// states orientation o, with a made-up GPS-like payload after it.
func jpegWithOrientation(t *testing.T, img image.Image, o int, bigEndian bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	var order binary.AppendByteOrder = binary.LittleEndian
	mark := "II"
	if bigEndian {
		order, mark = binary.BigEndian, "MM"
	}
	tiff := []byte(mark)
	tiff = order.AppendUint16(tiff, 42)
	tiff = order.AppendUint32(tiff, 8) // the first directory follows the header
	tiff = order.AppendUint16(tiff, 1) // one entry
	tiff = order.AppendUint16(tiff, 0x0112)
	tiff = order.AppendUint16(tiff, 3) // SHORT
	tiff = order.AppendUint32(tiff, 1)
	tiff = order.AppendUint16(tiff, uint16(o))
	tiff = order.AppendUint16(tiff, 0)
	tiff = order.AppendUint32(tiff, 0)
	tiff = append(tiff, "GPS 51.5074N 0.1278W"...)
	app1 := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xff, 0xd8, 0xff, 0xe1}
	out = binary.BigEndian.AppendUint16(out, uint16(len(app1)+2))
	out = append(out, app1...)
	return append(out, buf.Bytes()[2:]...)
}

// near reports whether two colours are close enough to be the same quarter
// after JPEG compression.
func near(a color.Color, b color.RGBA) bool {
	r, g, bl, _ := a.RGBA()
	d := func(x uint32, y uint8) int {
		v := int(x>>8) - int(y)
		if v < 0 {
			return -v
		}
		return v
	}
	return d(r, b.R) < 40 && d(g, b.G) < 40 && d(bl, b.B) < 40
}

func decodeOut(t *testing.T, r rendition) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(r.Data))
	if err != nil {
		t.Fatalf("the output is not a picture: %v", err)
	}
	if b := img.Bounds(); b.Dx() != r.Width || b.Dy() != r.Height {
		t.Fatalf("the output is %dx%d but says %dx%d", b.Dx(), b.Dy(), r.Width, r.Height)
	}
	return img
}

func TestEveryOrientationComesOutUpright(t *testing.T) {
	for o := 1; o <= 8; o++ {
		data := jpegWithOrientation(t, stored(o), o, o%2 == 0)
		out, w, h, err := renderVariants(data, []Variant{{Name: "full", Width: 64, Height: 64, Fit: Contain}}, 1<<20)
		if err != nil {
			t.Fatalf("orientation %d: %v", o, err)
		}
		if w != visualW || h != visualH {
			t.Errorf("orientation %d: the picture is reported as %dx%d, want %dx%d", o, w, h, visualW, visualH)
		}
		img := decodeOut(t, out[0])
		if out[0].Width != visualW || out[0].Height != visualH {
			t.Errorf("orientation %d: output is %dx%d", o, out[0].Width, out[0].Height)
			continue
		}
		for _, p := range []image.Point{{8, 8}, {56, 8}, {8, 24}, {56, 24}} {
			if got, want := img.At(p.X, p.Y), visual(p.X, p.Y); !near(got, want) {
				t.Errorf("orientation %d: pixel %v is %v, want about %v", o, p, got, want)
			}
		}
		if bytes.Contains(out[0].Data, []byte("Exif")) || bytes.Contains(out[0].Data, []byte("GPS")) {
			t.Errorf("orientation %d: the output still carries metadata", o)
		}
	}
}

func TestContainNeverEnlargesAndCoverFillsTheBox(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, stored(1), nil); err != nil {
		t.Fatal(err)
	}
	out, _, _, err := renderVariants(buf.Bytes(), []Variant{
		{Name: "big", Width: 1000, Height: 1000, Fit: Contain},
		{Name: "small", Width: 16, Height: 16, Fit: Contain},
		{Name: "square", Width: 20, Height: 20, Fit: Cover},
		{Name: "tall", Width: 10, Height: 30, Fit: Cover},
		{Name: "grown", Width: 128, Height: 128, Fit: Cover},
	}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]int{"big": {64, 32}, "small": {16, 8}, "square": {20, 20}, "tall": {10, 30}, "grown": {128, 128}}
	for _, r := range out {
		decodeOut(t, r)
		if w := want[r.Name]; r.Width != w[0] || r.Height != w[1] {
			t.Errorf("%s is %dx%d, want %dx%d", r.Name, r.Width, r.Height, w[0], w[1])
		}
		if r.ContentType != "image/jpeg" {
			t.Errorf("%s is %s; an opaque picture should come out as JPEG", r.Name, r.ContentType)
		}
	}
	if len(out) != 5 {
		t.Fatalf("%d renditions", len(out))
	}
	// A square cut from the middle of a wide picture shows both halves.
	sq := decodeOut(t, out[2])
	if !near(sq.At(2, 2), red) || !near(sq.At(17, 2), green) || !near(sq.At(2, 17), blue) {
		t.Errorf("the square is not cut from the middle: %v %v %v", sq.At(2, 2), sq.At(17, 2), sq.At(2, 17))
	}
}

func TestTransparentPicturesStayPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for i := 0; i < 40; i++ {
		img.SetNRGBA(i, i, color.NRGBA{255, 0, 0, 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	out, _, _, err := renderVariants(buf.Bytes(), []Variant{{Name: "s", Width: 20, Height: 20, Fit: Cover}}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].ContentType != "image/png" {
		t.Fatalf("a transparent picture came out as %s", out[0].ContentType)
	}
	if _, _, _, a := decodeOut(t, out[0]).At(19, 0).RGBA(); a != 0 {
		t.Errorf("a transparent corner has alpha %d", a)
	}

	// An opaque PNG becomes a JPEG.
	solid := image.NewRGBA(image.Rect(0, 0, 40, 40))
	for i := range solid.Pix {
		solid.Pix[i] = 255
	}
	buf.Reset()
	_ = png.Encode(&buf, solid)
	out, _, _, err = renderVariants(buf.Bytes(), []Variant{{Name: "s", Width: 20, Height: 20, Fit: Cover}}, 1<<20)
	if err != nil || out[0].ContentType != "image/jpeg" {
		t.Errorf("an opaque PNG: %v, %v", out, err)
	}
}

func TestGIFAndWebPAreRead(t *testing.T) {
	pal := image.NewPaletted(image.Rect(0, 0, 30, 30), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, pal, nil); err != nil {
		t.Fatal(err)
	}
	if out, w, h, err := renderVariants(buf.Bytes(), []Variant{{Name: "s", Width: 10, Height: 10, Fit: Cover}}, 1<<20); err != nil || w != 30 || h != 30 || out[0].Width != 10 {
		t.Errorf("GIF: %dx%d, %v", w, h, err)
	}
	// The smallest lossy WebP: one pixel.
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	if out, w, h, err := renderVariants(webp, []Variant{{Name: "s", Width: 4, Height: 4, Fit: Cover}}, 1<<20); err != nil || w != 1 || h != 1 || out[0].Width != 4 {
		t.Errorf("WebP: %dx%d, %v", w, h, err)
	}
}

// pngHeaderClaiming returns the first chunk of a PNG that says it is w by h,
// with no pixels after it.
func pngHeaderClaiming(w, h uint32) []byte {
	ihdr := []byte("IHDR")
	ihdr = binary.BigEndian.AppendUint32(ihdr, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 2, 0, 0, 0)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = binary.BigEndian.AppendUint32(out, 13)
	out = append(out, ihdr...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(ihdr))
}

func TestHugePicturesAreRefusedBeforeDecoding(t *testing.T) {
	// 45 bytes that claim to be 30000 by 30000: decoding it would ask for
	// gigabytes.
	_, _, _, err := renderVariants(pngHeaderClaiming(30000, 30000), []Variant{{Name: "s", Width: 10, Height: 10}}, 24_000_000)
	if !errors.Is(err, errTooManyPixels) {
		t.Errorf("err = %v, want errTooManyPixels", err)
	}
	// Just over the limit is refused, just under is not refused for size.
	if _, _, _, err := renderVariants(pngHeaderClaiming(1001, 1000), nil, 1_000_000); !errors.Is(err, errTooManyPixels) {
		t.Errorf("1001x1000 against a limit of a million: %v", err)
	}
	if _, _, _, err := renderVariants(pngHeaderClaiming(1000, 1000), nil, 1_000_000); errors.Is(err, errTooManyPixels) {
		t.Errorf("1000x1000 against a limit of a million was refused for size")
	}
}

func TestBrokenPicturesAreRefused(t *testing.T) {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, stored(1), nil)
	whole := buf.Bytes()
	cases := map[string][]byte{
		"cut in half":      whole[:len(whole)/2],
		"header only":      pngHeaderClaiming(10, 10),
		"not a picture":    []byte("%PDF-1.7 this is not a picture at all"),
		"empty":            nil,
		"a script":         []byte("<svg onload=alert(1)>"),
		"zero by zero PNG": pngHeaderClaiming(0, 0),
	}
	for name, data := range cases {
		if _, _, _, err := renderVariants(data, []Variant{{Name: "s", Width: 10, Height: 10}}, 1<<20); !errors.Is(err, errNotAPicture) {
			t.Errorf("%s: err = %v, want errNotAPicture", name, err)
		}
	}
}

func TestOrientationReaderSurvivesNonsense(t *testing.T) {
	good := jpegWithOrientation(t, stored(1), 6, false)
	if got := exifOrientation(good); got != 6 {
		t.Fatalf("orientation = %d, want 6", got)
	}
	// Every truncation and a few corruptions must give an answer from 1 to
	// 8 without panicking.
	for n := 0; n < 80 && n < len(good); n++ {
		if o := exifOrientation(good[:n]); o < 1 || o > 8 {
			t.Fatalf("cut at %d: orientation %d", n, o)
		}
	}
	for i := 4; i < 40; i++ {
		bad := append([]byte(nil), good...)
		bad[i] = 0xff
		if o := exifOrientation(bad); o < 1 || o > 8 {
			t.Fatalf("byte %d corrupted: orientation %d", i, o)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, stored(1))
	if o := exifOrientation(buf.Bytes()); o != 1 {
		t.Errorf("a PNG has orientation %d", o)
	}
}
