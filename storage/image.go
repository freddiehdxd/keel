package storage

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	// The decoders register themselves; these four are the formats in Images.
	_ "image/gif"
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Fit says how a picture is fitted into a variant's box.
type Fit int

const (
	// Contain shrinks the picture until it fits inside the box, keeping its
	// shape. A picture already smaller than the box keeps its size.
	Contain Fit = iota
	// Cover fills the box exactly, cutting away what does not fit, from the
	// middle. Use it for avatars and thumbnails that must all be one size.
	Cover
)

// Variant is a resized copy of an uploaded picture, made once when the
// upload is checked.
type Variant struct {
	// Name identifies the variant, for example "small". Lower-case letters,
	// digits, "-" and "_".
	Name string
	// Width and Height are the box in pixels, 1 to 4096.
	Width, Height int
	// Fit is how the picture is fitted into the box.
	Fit Fit
}

// DefaultMaxPixels is the largest picture, in pixels, that is decoded when a
// kind does not say. Decoding takes memory in proportion to the pixel count,
// whatever the file's size on disk: at this limit, up to about 300 MB for a
// moment.
const DefaultMaxPixels = 24_000_000

// jpegQuality is the quality of re-encoded photos.
const jpegQuality = 85

var (
	// errTooManyPixels means the picture is larger than the kind allows.
	errTooManyPixels = errors.New("storage: the picture has too many pixels")
	// errNotAPicture means the data could not be read as a picture.
	errNotAPicture = errors.New("storage: the data is not a picture that can be read")
)

// rendition is one finished variant.
type rendition struct {
	Name          string
	ContentType   string
	Data          []byte
	Width, Height int
}

// renderVariants reads a picture and makes each variant of it. It returns
// the variants and the picture's own upright width and height.
//
// The picture's stated size is checked against maxPixels before any pixel is
// decoded, so a small file that claims to be enormous costs nothing. Photos
// are turned upright from their EXIF orientation. The results are encoded
// afresh, so they carry none of the original's metadata (camera, time, GPS
// position): JPEG for opaque pictures, PNG for ones with transparency.
func renderVariants(data []byte, variants []Variant, maxPixels int) (out []rendition, width, height int, err error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, errNotAPicture
	}
	if int64(cfg.Width)*int64(cfg.Height) > int64(maxPixels) {
		return nil, 0, 0, errTooManyPixels
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, errNotAPicture
	}
	orientation := exifOrientation(data)
	turned := orientation >= 5 // the saved picture lies on its side
	sb := src.Bounds()
	width, height = sb.Dx(), sb.Dy()
	if turned {
		width, height = height, width
	}
	opaque := true
	if o, ok := src.(interface{ Opaque() bool }); ok {
		opaque = o.Opaque()
	}

	for _, v := range variants {
		// Work out the result's size in upright terms.
		w, h := v.Width, v.Height
		if v.Fit == Contain {
			w, h = width, height
			if w > v.Width {
				w, h = v.Width, max(1, height*v.Width/width)
			}
			if h > v.Height {
				w, h = max(1, width*v.Height/height), v.Height
			}
		}
		// Scale in the saved picture's own terms, then turn the small
		// result: turning the original first would copy every pixel.
		sw, sh := w, h
		if turned {
			sw, sh = h, w
		}
		crop := sb
		if v.Fit == Cover {
			// The largest centred part of the picture with the box's shape.
			cw, ch := sb.Dx(), sb.Dx()*sh/sw
			if ch > sb.Dy() {
				cw, ch = sb.Dy()*sw/sh, sb.Dy()
			}
			cw, ch = max(1, cw), max(1, ch)
			x0, y0 := sb.Min.X+(sb.Dx()-cw)/2, sb.Min.Y+(sb.Dy()-ch)/2
			crop = image.Rect(x0, y0, x0+cw, y0+ch)
		}
		small := image.NewRGBA(image.Rect(0, 0, sw, sh))
		xdraw.CatmullRom.Scale(small, small.Bounds(), src, crop, draw.Src, nil)
		upright := orient(small, orientation)

		var buf bytes.Buffer
		r := rendition{Name: v.Name, Width: w, Height: h}
		if opaque {
			r.ContentType = "image/jpeg"
			err = jpeg.Encode(&buf, upright, &jpeg.Options{Quality: jpegQuality})
		} else {
			r.ContentType = "image/png"
			err = png.Encode(&buf, upright)
		}
		if err != nil {
			return nil, 0, 0, err
		}
		r.Data = buf.Bytes()
		out = append(out, r)
	}
	return out, width, height, nil
}

// orient returns img turned upright for EXIF orientation o. The orientation
// says where the saved picture's first row and first column belong in the
// upright one; each case below reads the upright pixel (x, y) from the saved
// pixel that holds it.
func orient(img *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	ow, oh := w, h
	if o >= 5 {
		ow, oh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			var sx, sy int
			switch o {
			case 2: // mirrored left to right
				sx, sy = w-1-x, y
			case 3: // upside down
				sx, sy = w-1-x, h-1-y
			case 4: // mirrored top to bottom
				sx, sy = x, h-1-y
			case 5: // mirrored along the diagonal
				sx, sy = y, x
			case 6: // on its side, needs a quarter turn clockwise
				sx, sy = y, h-1-x
			case 7: // mirrored along the other diagonal
				sx, sy = w-1-y, h-1-x
			case 8: // on its side, needs a quarter turn anticlockwise
				sx, sy = w-1-y, x
			}
			out.SetRGBA(x, y, img.RGBAAt(sx, sy))
		}
	}
	return out
}
